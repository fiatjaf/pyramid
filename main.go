package main

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/khatru"
	"fiatjaf.com/nostr/khatru/policies"
	"fiatjaf.com/nostr/nip11"
	"fiatjaf.com/nostr/nip45/hyperloglog"
	"fiatjaf.com/nostr/sdk"
	kvstore_lmdb "fiatjaf.com/nostr/sdk/kvstore/lmdb"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/sync/errgroup"

	"github.com/fiatjaf/pyramid/blossom"
	"github.com/fiatjaf/pyramid/bookmarks"
	"github.com/fiatjaf/pyramid/favorites"
	"github.com/fiatjaf/pyramid/global"
	"github.com/fiatjaf/pyramid/global/relays"
	"github.com/fiatjaf/pyramid/grasp"
	"github.com/fiatjaf/pyramid/groups"
	"github.com/fiatjaf/pyramid/imgproxy"
	"github.com/fiatjaf/pyramid/inbox"
	"github.com/fiatjaf/pyramid/internal"
	"github.com/fiatjaf/pyramid/linkpreview"
	"github.com/fiatjaf/pyramid/moderated"
	"github.com/fiatjaf/pyramid/network"
	"github.com/fiatjaf/pyramid/nsite"
	"github.com/fiatjaf/pyramid/operator"
	"github.com/fiatjaf/pyramid/paywall"
	"github.com/fiatjaf/pyramid/personal"
	"github.com/fiatjaf/pyramid/popular"
	"github.com/fiatjaf/pyramid/pyramid"
	"github.com/fiatjaf/pyramid/search"
	"github.com/fiatjaf/pyramid/stream"
	"github.com/fiatjaf/pyramid/uppermost"
	"github.com/fiatjaf/pyramid/wot"
	"github.com/rs/cors"
	"github.com/rs/zerolog"
)

var (
	relay *khatru.Relay
	log   zerolog.Logger
)

//go:embed static/*
var static embed.FS

func main() {
	if err := global.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "couldn't initialize: %s\n", err)
		os.Exit(7)
		return
	}

	log = global.Log
	log.Info().Str("version", currentVersion).Msg("running pyramid")

	pyramid.AbsoluteKey = global.Settings.RelayInternalSecretKey.Public()

	if global.Settings.Search.Enable {
		if err := search.Init(); err != nil {
			log.Fatal().Err(err).Msg("couldn't initialize search")
			return
		}
	}

	if global.Settings.ValidateSchema {
		if err := setSchemaValidator(true); err != nil {
			log.Error().Err(err).Msg("failed to load schema validator")
		}
	}
	defer groups.ShutdownEmbeddedLiveKit()
	defer global.End()
	defer search.End()

	// stuff we have to initialize
	fillInRelevantUsersMapping()

	if !global.S.NoAutoUpdates {
		// start periodic version checking
		go func() {
			for {
				fetchLatestVersion()
				time.Sleep(time.Hour * 3)
			}
		}()
	}

	// cleanup expired invite codes
	go func() {
		for {
			deleted, err := cleanupExpiredInvites()
			if err != nil {
				log.Error().Err(err).Msg("failed to cleanup expired invites")
			} else if deleted > 0 {
				log.Info().Int("deleted", deleted).Msg("cleaned up expired invites")
			}
			time.Sleep(time.Hour * 6)
		}
	}()

	if err := pyramid.LoadManagement(); err != nil {
		log.Fatal().Err(err).Msg("failed to load members")
		return
	}

	// init main relay
	relay = global.NewRelay()
	relays.MainRelay = relay
	relay.Info.Name = "main" // for debugging purposes
	relay.ServiceURL = global.Settings.WSScheme() + global.Settings.Domain
	relay.Negentropy = true

	// cache pinned event at startup
	global.CachePinnedEvent(global.RelayMain)

	// init sdk
	global.Nostr = sdk.NewSystem()
	global.Nostr.Store = global.IL.System
	if kv, err := kvstore_lmdb.NewStore(filepath.Join(global.S.DataPath, "sdk-kv")); err != nil {
		log.Fatal().Err(err).Msg("failed to open sdk kvstore")
		return
	} else {
		global.Nostr.KVStore = kv
	}

	// init setup routes (no auth required) -- for one-time use only
	if global.Settings.Domain == "" {
		relay.Router().HandleFunc("/setup/domain", domainSetupHandler)
	}
	if !pyramid.HasRootUsers() {
		relay.Router().HandleFunc("/setup/root", rootUserSetupHandler)
	}

	// init basic http routes
	relay.Router().HandleFunc("GET /action", actionHandler)
	relay.Router().HandleFunc("POST /action", actionHandler)
	relay.Router().HandleFunc("GET /settings", settingsHandler)
	relay.Router().HandleFunc("POST /settings", settingsHandler)
	relay.Router().HandleFunc("GET /clients", detailsHandler)
	relay.Router().HandleFunc("GET /clients/{clientId}", clientDetailsHandler)
	relay.Router().HandleFunc("GET /event/{db}/{id}", databaseEventJSONHandler)
	relay.Router().HandleFunc("DELETE /database/{db}/{id}", deleteDatabaseEventHandler)
	relay.Router().HandleFunc("POST /database/delete", deleteDatabaseEventsHandler)
	relay.Router().HandleFunc("GET /database", databaseHandler)
	relay.Router().HandleFunc("POST /database", databaseHandler)
	relay.Router().HandleFunc("GET /database/inject", injectHandler)
	relay.Router().HandleFunc("POST /database/inject", injectHandler)
	relay.Router().HandleFunc("GET /database/blocks", databaseBlocksHandler)
	relay.Router().HandleFunc("POST /database/blocks/defrag", databaseBlocksDefragHandler)
	relay.Router().HandleFunc("GET /log", logHandler)
	relay.Router().HandleFunc("/search/reindex", search.StreamingReindexHTML)
	relay.Router().HandleFunc("GET /u", memberPageHandler)
	relay.Router().HandleFunc("POST /u", memberPageHandler)
	relay.Router().HandleFunc("GET /u/{pubkey}", memberPageHandler)
	relay.Router().HandleFunc("POST /u/sync", syncHandler)
	relay.Router().HandleFunc("/wot", wot.PageHandler)
	relay.Router().HandleFunc("/wot/", wot.PageHandler)
	relay.Router().HandleFunc("POST /wot/check-wot", wot.CheckHandler)
	relay.Router().HandleFunc("GET /stats", statsHandler)
	relay.Router().HandleFunc("/update", updateHandler)
	relay.Router().HandleFunc("/restart", restartHandler)
	relay.Router().HandleFunc("/icon/{relayId}", iconHandler)
	relay.Router().HandleFunc("/forum/", forumHandler)
	relay.Router().HandleFunc("/.well-known/nostr.json", nip05Handler)
	relay.Router().Handle("/static/", http.FileServer(http.FS(static)))
	relay.Router().HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		if global.Settings.RelayIcon != "" {
			http.Redirect(w, r, global.Settings.RelayIcon, 302)
		} else {
			http.Redirect(w, r, "/static/icon.png", 302)
		}
	})
	relay.Router().HandleFunc("/{$}", inviteTreeHandler)

	// init sub relays
	grasp.Init(relay)
	groups.Init(relay)
	blossom.Init(relay)
	paywall.Init(relay)
	stream.Init(relay)
	operator.Init(relay)
	imgproxy.Init()
	linkpreview.Init()
	favorites.Init()
	bookmarks.Init()
	inbox.Init()
	network.Init()
	nsite.Init()

	// start background web-of-trust computation (needed by inbox and operator)
	wot.StartBackgroundComputation()
	internal.Init()
	personal.Init()
	moderated.Init()
	popular.Init()
	uppermost.Init()

	initScheduledRelay()

	// setup main relay hooks and so on
	relay.QueryStored = queryStored
	relay.Count = func(ctx context.Context, filter nostr.Filter) (uint32, error) {
		// ignore groups in this case for now
		return global.IL.Main.CountEvents(filter)
	}
	relay.CountHLL = func(ctx context.Context, filter nostr.Filter, offset int) (uint32, *hyperloglog.HyperLogLog, error) {
		hll := hyperloglog.New(offset)
		count := uint32(0)
		for evt := range global.IL.Main.QueryEvents(filter, global.Settings.Limits.MaxQueryLimit) {
			hll.Add(evt.PubKey)
			count++
		}
		return count, hll, nil
	}
	relay.StoreEvent = func(ctx context.Context, event nostr.Event) error {
		if global.Settings.AcceptScheduledEvents && event.CreatedAt > nostr.Now()+60 {
			// future scheduled events
			scheduled.BroadcastEvent(event)
			return global.IL.Scheduled.SaveEvent(event)
		} else {
			// normal logic
			return saveToMain(event)
		}
	}
	relay.ReplaceEvent = func(ctx context.Context, event nostr.Event) error {
		_, err := replaceOnMain(event)
		return err
	}
	relay.DeleteEvent = func(ctx context.Context, id nostr.ID) error {
		for evt := range global.IL.Main.QueryEvents(nostr.Filter{IDs: []nostr.ID{id}}, 1) {
			if evt.Tags.Find("h") == nil {
				continue
			}
			if evt.CreatedAt < nostr.Now()-60*60*2 /* 2 hours */ {
				return errors.New("can't delete very old group message")
			}
		}

		// try to delete from everywhere
		if err := deleteFromMain(id); err != nil {
			return err
		}
		if err := global.IL.Scheduled.DeleteEvent(id); err != nil {
			return err
		}
		return nil
	}

	// do not expire groups stuff, but do expire main stuff
	relay.StartExpirationManager(
		func(ctx context.Context, filter nostr.Filter) iter.Seq[nostr.Event] {
			return global.IL.Main.QueryEvents(filter, 1_000)
		},
		func(ctx context.Context, id nostr.ID) error {
			return global.IL.Main.DeleteEvent(id)
		},
		func(ctx context.Context, evt nostr.Event) {
			if relay.OnEventDeleted != nil {
				relay.OnEventDeleted(ctx, evt)
			}
		},
	)

	relay.OnRequest = policies.SeqRequest(
		policies.NoComplexFilters,
		func(ctx context.Context, filter nostr.Filter) (bool, string) {
			if reject, msg := global.RejectTooManyOpenSubscriptions(ctx, filter); reject {
				return reject, msg
			}

			if !global.Settings.Search.Enable && filter.Search != "" {
				return true, "search is disabled"
			}

			if filter.Tags["h"] != nil {
				// nip29 logic
				if global.Settings.Groups.Enabled {
					return groups.RequestAuthWhenNecessary(ctx, filter)
				} else {
					return true, "groups are disabled"
				}
			}

			// normal logic
			return rejectInviteRequestsNonAuthed(ctx, filter)
		},
	)
	relay.OnEvent = func(ctx context.Context, event nostr.Event) (reject bool, msg string) {
		if len(event.Content) > global.Settings.Limits.MaxEventSize {
			return true, "content is too big"
		}

		// we don't allow deleting old messages in groups, so we have to reject here
		if event.Kind == nostr.KindDeletion {
			for e := range event.Tags.FindAll("e") {
				if eid, err := nostr.IDFromHex(e[1]); err == nil {
					for evt := range global.IL.Main.QueryEvents(nostr.Filter{IDs: []nostr.ID{eid}}, 1) {
						if evt.Tags.Find("h") == nil {
							continue
						}
						if evt.CreatedAt < nostr.Now()-60*60*2 /* 2 hours */ {
							return true, "can't delete very old group message"
						}
					}
				}
			}
		}

		if event.Tags.Find("h") != nil {
			// nip29 logic
			if global.Settings.Groups.Enabled {
				return groups.RejectEvent(ctx, event)
			} else {
				return true, "groups are disabled"
			}
		} else {
			// normal logic
			return policies.SeqEvent(
				policies.PreventTooManyIndexableTags(global.Settings.Limits.MaxIndexableTags, []nostr.Kind{3}, nil),
				policies.PreventTooManyIndexableTags(global.Settings.Limits.MaxEntriesInFollowList, nil, []nostr.Kind{3}),
				policies.RejectUnprefixedNostrReferences,
				grasp.RejectIncomingEvent,
				policies.PreventNormalDuplicates(global.IL.Main.QueryEvents),
				basicRejectionLogic,
			)(ctx, event)
		}
	}

	relay.OnEventSaved = func(ctx context.Context, event nostr.Event) {
		if h := event.Tags.Find("h"); h != nil {
			// nip29 logic
			groups.HandleEventSaved(event)
			return
		}

		// normal logic
		switch event.Kind {
		case 6, 7, 9321, 9735, 9802, 1, 1111, 1244:
			processReactions(ctx, event)
		case 0, 3, 10019:
			global.IL.System.ReplaceEvent(event)
		case 1163:
			// NIP-63 paywall event - already handled in basicRejectionLogic
			// recompute user paywall to ensure consistency
			paywall.RecomputeMemberPaywall(ctx, event.PubKey)
		}

		// replaceable events are archived
		if event.Kind.IsReplaceable() {
			archiveEvent(event)
		}

		// any replaceable event can potentially be referenced by a paywall
		if event.Kind.IsReplaceable() || event.Kind.IsAddressable() {
			for by := range paywall.ReferencedBy(event) {
				paywall.RecomputeMemberPaywall(ctx, by)
			}
		}
	}

	relay.OnEventDeleted = handleDeleted

	relay.OnEphemeralEvent = func(ctx context.Context, event nostr.Event) {
		switch event.Kind {
		case 28934:
			processJoinRequest(ctx, event)
		case 28936:
			processLeaveRequest(ctx, event)
		}
	}

	relay.OnConnect = onConnect
	relay.PreventBroadcast = preventBroadcast

	relay.ManagementAPI.AllowPubKey = allowPubKeyHandler
	relay.ManagementAPI.BanEvent = banEventHandler
	relay.ManagementAPI.BanPubKey = banPubKeyHandler
	relay.ManagementAPI.ListAllowedPubKeys = listAllowedPubKeysHandler
	relay.ManagementAPI.ListBannedPubKeys = listBannedPubKeysHandler
	relay.ManagementAPI.ChangeRelayName = changeRelayNameHandler
	relay.ManagementAPI.ChangeRelayDescription = changeRelayDescriptionHandler
	relay.ManagementAPI.ChangeRelayIcon = changeRelayIconHandler
	relay.ManagementAPI.ListAllowedKinds = listAllowedKindsHandler
	relay.ManagementAPI.AllowKind = allowKindHandler
	relay.ManagementAPI.DisallowKind = disallowKindHandler
	relay.ManagementAPI.ListBlockedIPs = listBlockedIPsHandler
	relay.ManagementAPI.BlockIP = blockIPHandler
	relay.ManagementAPI.UnblockIP = unblockIPHandler
	relay.ManagementAPI.CreateRole = createRoleHandler
	relay.ManagementAPI.EditRole = editRoleHandler
	relay.ManagementAPI.DeleteRole = deleteRoleHandler
	relay.ManagementAPI.AssignRole = assignRoleHandler
	relay.ManagementAPI.UnassignRole = unassignRoleHandler
	relay.OverwriteRelayInformation = func(ctx context.Context, r *http.Request, info nip11.RelayInformationDocument) nip11.RelayInformationDocument {
		// prevent flotilla from doing its negentropy here as it is incompatible with our groups approach
		if strings.Contains(r.Header.Get("User-Agent"), "aiohttp") || strings.Contains(r.Referer(), "flotilla") {
			if idx := slices.Index(info.SupportedNIPs, 77); idx != -1 {
				info.SupportedNIPs[idx] = info.SupportedNIPs[len(info.SupportedNIPs)-1]
				info.SupportedNIPs = info.SupportedNIPs[0 : len(info.SupportedNIPs)-1]
			}
		}

		info.SupportedNIPs = append(info.SupportedNIPs, 43)
		if global.Settings.Search.Enable {
			info.SupportedNIPs = append(info.SupportedNIPs, 50)
		}
		if global.Settings.Groups.Enabled {
			info.SupportedNIPs = append(info.SupportedNIPs, 29)
		}
		if global.Settings.AcceptScheduledEvents {
			info.SupportedNIPs = append(info.SupportedNIPs, 16)
		}
		if global.Settings.Paywall.Enabled {
			info.SupportedNIPs = append(info.SupportedNIPs, 63)
		}

		pk := global.Settings.RelayInternalSecretKey.Public()
		info.Self = &pk
		for root := range pyramid.GetChildren(pk) {
			info.PubKey = &root
			break
		}

		info.Name = global.Settings.RelayName
		info.Description = global.Settings.RelayDescription
		info.Contact = global.Settings.RelayContact
		info.Icon = global.Settings.RelayIcon
		info.Limitation = &nip11.RelayLimitationDocument{
			RestrictedWrites: true,
			MaxMessageLength: global.Settings.Limits.MaxEventSize,
			MaxEventTags:     global.Settings.Limits.MaxIndexableTags,
			MaxSubscriptions: global.Settings.Limits.MaxSubscriptionsOpen,
			MaxLimit:         global.Settings.Limits.MaxQueryLimit,
		}
		info.Software = "https://github.com/fiatjaf/pyramid"
		info.Version = currentVersion
		return info
	}

	// start SFTP server if enabled
	if global.Settings.FTP.Enabled && global.Settings.FTP.Password != "" {
		if err := startSFTP(); err != nil {
			log.Error().Err(err).Msg("failed to start SFTP server")
		}
	} else if global.Settings.FTP.Enabled && global.Settings.FTP.Password == "" {
		log.Warn().Msg("FTP server is enabled but no password is set - not starting server")
	}

	start()
}

var (
	restarting         = errors.New("::restarting::")
	updating           = errors.New("::updating::")
	cancelStartContext context.CancelCauseFunc
)

func restartSoon() {
	log.Info().Msg("restarting in 1 second")
	groups.ShutdownEmbeddedLiveKit()
	time.Sleep(time.Second * 1)
	cancelStartContext(restarting)
}

func start() {
	for {
		var ctx context.Context
		ctx, cancelStartContext = context.WithCancelCause(context.Background())

		ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		err := run(ctx)
		cause := context.Cause(ctx)
		cancel()

		if cause == restarting {
			// start again
			continue
		}

		if cause == updating {
			// performUpdateInPlace() will replace this process with syscall.Exec(),
			// so we must not return from main() (that would exit the process before it gets there)
			select {}
		}

		if err != nil {
			log.Debug().Err(err).Msg("exit reason")
		}
		return
	}
}

func run(ctx context.Context) error {
	mux := http.NewServeMux()

	mux.Handle("/"+global.Settings.Internal.HTTPBasePath+"/", internal.Relay)
	mux.Handle("/"+global.Settings.Internal.HTTPBasePath, internal.Relay)

	mux.Handle("/"+global.Settings.Personal.HTTPBasePath+"/", personal.Relay)
	mux.Handle("/"+global.Settings.Personal.HTTPBasePath, personal.Relay)

	mux.Handle("/"+global.Settings.Favorites.HTTPBasePath+"/", favorites.Relay)
	mux.Handle("/"+global.Settings.Favorites.HTTPBasePath, favorites.Relay)

	mux.Handle("/"+global.Settings.Bookmarks.HTTPBasePath+"/all/", bookmarks.AllRelay)
	mux.Handle("/"+global.Settings.Bookmarks.HTTPBasePath+"/all", bookmarks.AllRelay)
	mux.Handle("/"+global.Settings.Bookmarks.HTTPBasePath+"/", bookmarks.Relay)
	mux.Handle("/"+global.Settings.Bookmarks.HTTPBasePath, bookmarks.Relay)

	mux.Handle("/blossom/", blossom.Handler)
	mux.Handle("/blossom", blossom.Handler)

	mux.Handle("/grasp/", grasp.Handler)
	mux.Handle("/grasp", grasp.Handler)

	mux.Handle("/groups/", groups.Handler)
	mux.Handle("/groups", groups.Handler)
	mux.Handle("/.well-known/nip29/", groups.Handler)

	mux.Handle("/stream/", stream.Handler)
	mux.Handle("/stream", stream.Handler)

	mux.Handle("/imgproxy/", imgproxy.Handler)
	mux.Handle("/imgproxy", imgproxy.Handler)

	mux.Handle("/linkpreview/", linkpreview.Handler)
	mux.Handle("/linkpreview", linkpreview.Handler)
	mux.Handle("POST /link/preview", linkpreview.Handler)

	mux.Handle("/"+global.Settings.Inbox.HTTPBasePath+"/", inbox.Relay)
	mux.Handle("/"+global.Settings.Inbox.HTTPBasePath, inbox.Relay)

	mux.Handle("/"+global.Settings.Network.HTTPBasePath+"/", network.Relay)
	mux.Handle("/"+global.Settings.Network.HTTPBasePath, network.Relay)

	mux.Handle("/"+global.Settings.Popular.HTTPBasePath+"/", popular.Relay)
	mux.Handle("/"+global.Settings.Popular.HTTPBasePath, popular.Relay)

	mux.Handle("/"+global.Settings.Uppermost.HTTPBasePath+"/", uppermost.Relay)
	mux.Handle("/"+global.Settings.Uppermost.HTTPBasePath, uppermost.Relay)

	// Keep pending moderation queue as separate relay so its NIP-86 methods
	// operate on votes while queue events stay hidden from public relay.
	mux.Handle("/"+global.Settings.Moderated.HTTPBasePath+"/pending/", moderated.PendingRelay)
	mux.Handle("/"+global.Settings.Moderated.HTTPBasePath+"/pending", moderated.PendingRelay)
	mux.Handle("/"+global.Settings.Moderated.HTTPBasePath+"/", moderated.Relay)
	mux.Handle("/"+global.Settings.Moderated.HTTPBasePath, moderated.Relay)

	mux.Handle("/paywall/", paywall.Handler)
	mux.Handle("/paywall", paywall.Handler)

	mux.Handle("/nsite/", nsite.Handler)
	mux.Handle("/nsite", nsite.Handler)

	mux.Handle("/po/", cors.AllowAll().Handler(operator.Handler))
	mux.Handle("/po", cors.AllowAll().Handler(operator.Handler))

	mux.Handle("/scheduled/", scheduled)
	mux.Handle("/scheduled", scheduled)

	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// nip-ad group nickname redirects: /<nickname> -> /groups/<groupId>
		if global.Settings.Groups.NIPAD.Enabled && r.Header.Get("Upgrade") != "websocket" {
			if nickname := strings.Trim(r.URL.Path, "/"); nickname != "" && !strings.Contains(nickname, "/") {
				if groupId, ok := groups.ResolveNickname(nickname); ok {
					http.Redirect(w, r, "/groups/"+groupId, http.StatusFound)
					return
				}
			}
		}
		relay.ServeHTTP(w, r)
	}))

	mainHandler := setupCheckMiddleware(mux)
	externalHandler := ipBlockMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.TrimSpace(r.Host)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.ToLower(host)

		// proxy to livekit server via subdomain
		if groups.EmbeddedLiveKitAvailable() && host == strings.ToLower("livekit."+global.Settings.Domain) {
			groups.LiveKitProxyHandler(w, r)
			return
		}

		// nsite gateway
		if nsite.MatchesHost(host) {
			nsite.GatewayHandler(w, r)
			return
		}

		// relays with special domains or subdomains
		var subRelay *khatru.Relay
		var basePath string
		switch host {
		case global.Settings.Internal.HTTPDomain:
			subRelay, basePath = internal.Relay, global.Settings.Internal.HTTPBasePath
		case global.Settings.Personal.HTTPDomain:
			subRelay, basePath = personal.Relay, global.Settings.Personal.HTTPBasePath
		case global.Settings.Favorites.HTTPDomain:
			subRelay, basePath = favorites.Relay, global.Settings.Favorites.HTTPBasePath
		case global.Settings.Bookmarks.HTTPDomain:
			if strings.HasPrefix(r.URL.Path, "/all") {
				subRelay, basePath = bookmarks.AllRelay, global.Settings.Bookmarks.HTTPBasePath+"/all"
			} else {
				subRelay, basePath = bookmarks.Relay, global.Settings.Bookmarks.HTTPBasePath
			}
		case global.Settings.Inbox.HTTPDomain:
			subRelay, basePath = inbox.Relay, global.Settings.Inbox.HTTPBasePath
		case global.Settings.Popular.HTTPDomain:
			subRelay, basePath = popular.Relay, global.Settings.Popular.HTTPBasePath
		case global.Settings.Uppermost.HTTPDomain:
			subRelay, basePath = uppermost.Relay, global.Settings.Uppermost.HTTPBasePath
		case global.Settings.Moderated.HTTPDomain:
			subRelay, basePath = moderated.Relay, global.Settings.Moderated.HTTPBasePath
		case global.Settings.Network.HTTPDomain:
			subRelay, basePath = network.Relay, global.Settings.Network.HTTPBasePath
		}
		if subRelay != nil {
			if r.Header.Get("Upgrade") == "websocket" ||
				r.Header.Get("Accept") == "application/nostr+json" ||
				r.Header.Get("Content-Type") == "application/nostr+json+rpc" {
				subRelay.WithServiceURL(global.Settings.WSScheme()+host).ServeHTTP(w, r)
				return
			}

			http.Redirect(w, r, global.Settings.HTTPScheme()+global.Settings.Domain+"/"+basePath+"/", http.StatusFound)
			return
		}

		// otherwise handle normally
		mainHandler.ServeHTTP(w, r)
	}))

	// the routes above now point to the current relays, so it's safe to kick out
	// clients still connected to relays that were replaced in the meantime
	global.DisconnectRetiredRelays()

	g, ctx := errgroup.WithContext(ctx)

	// copy here as we'll modify it
	port := global.S.Port

	if port == "443" {
		// if we don't have a domain name we'll listen only on port 80 without doing the autocert dance yet
		if global.Settings.Domain == "" {
			log.Info().Msg("no domain setup yet, running only on port 80 for now")
			port = "80"
		}
	}

	server := &http.Server{
		Addr:    global.S.Host + ":" + port,
		Handler: externalHandler,
		BaseContext: func(_ net.Listener) context.Context {
			return ctx
		},
	}

	if port == "443" {
		hosts := []string{
			global.Settings.Domain,
			"livekit." + global.Settings.Domain,
			"turn." + global.Settings.Domain,
		}

		for _, domain := range []string{
			global.Settings.Internal.HTTPDomain,
			global.Settings.Personal.HTTPDomain,
			global.Settings.Favorites.HTTPDomain,
			global.Settings.Bookmarks.HTTPDomain,
			global.Settings.Inbox.HTTPDomain,
			global.Settings.Popular.HTTPDomain,
			global.Settings.Uppermost.HTTPDomain,
			global.Settings.Moderated.HTTPDomain,
			global.Settings.Network.HTTPDomain,
		} {
			if domain != "" {
				hosts = append(hosts, domain)
			}
		}
		if global.Settings.Nsite.Enabled && global.Settings.Nsite.Domain != "" {
			hosts = append(hosts, global.Settings.Nsite.Domain)
		}

		manager := &autocert.Manager{
			Prompt: func(_ string) bool { return true },
			HostPolicy: func(ctx context.Context, host string) error {
				if nsite.MatchesHost(host) {
					return nil
				}
				return autocert.HostWhitelist(hosts...)(ctx, host)
			},
			Cache: autocert.DirCache("certs"),
		}

		// HTTP server on 80 for ACME challenges and user access
		httpServer := &http.Server{
			Addr:    global.S.Host + ":80",
			Handler: manager.HTTPHandler(externalHandler),
			BaseContext: func(_ net.Listener) context.Context {
				return ctx
			},
		}
		g.Go(func() error { return httpServer.ListenAndServe() })

		tlsConfig := manager.TLSConfig()
		origGetCert := tlsConfig.GetCertificate
		tlsConfig.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello.ServerName == "" {
				// when SNI is missing, use the configured domain.
				// since Pyramid serves a single domain, there is no ambiguity — we can safely serve its certificate.
				// see https://github.com/fiatjaf/pyramid/issues/14
				hello.ServerName = global.Settings.Domain
			}
			return origGetCert(hello)
		}

		// HTTPS server on 443
		httpsServer := &http.Server{
			Addr:      global.S.Host + ":443",
			Handler:   externalHandler,
			TLSConfig: tlsConfig,
			BaseContext: func(_ net.Listener) context.Context {
				return ctx
			},
		}

		livekitServer := &http.Server{
			Handler: http.HandlerFunc(groups.LiveKitProxyHandler),
			BaseContext: func(_ net.Listener) context.Context {
				return ctx
			},
		}

		tlsListener := newConnListener(&net.TCPAddr{IP: net.ParseIP(global.S.Host), Port: 443})
		livekitTLSListener := newConnListener(&net.TCPAddr{IP: net.ParseIP(global.S.Host), Port: 443})

		listener, err := net.Listen("tcp", global.S.Host+":443")
		if err != nil {
			return err
		}

		// accept raw TCP on 443, terminate TLS, then route by SNI
		g.Go(func() error {
			for {
				conn, err := listener.Accept()
				if err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}

				go func(conn net.Conn) {
					tlsConn := tls.Server(conn, tlsConfig)
					if err := tlsConn.Handshake(); err != nil {
						conn.Close()
						return
					}

					serverName := strings.ToLower(tlsConn.ConnectionState().ServerName)
					if serverName == "" {
						serverName = strings.ToLower(global.Settings.Domain)
					}

					switch serverName {
					case "turn." + strings.ToLower(global.Settings.Domain):
						if !groups.EmbeddedLiveKitRunning() {
							tlsConn.Close()
							return
						}
						defer tlsConn.Close()

						backend, err := net.Dial("tcp", "0.0.0.0:5349")
						if err != nil {
							tlsConn.Close()
							return
						}
						defer backend.Close()

						errCh := make(chan error, 2)
						go func() {
							_, err := io.Copy(backend, tlsConn)
							errCh <- err
						}()
						go func() {
							_, err := io.Copy(tlsConn, backend)
							errCh <- err
						}()
						<-errCh
						return
					case "livekit." + strings.ToLower(global.Settings.Domain):
						if err := livekitTLSListener.Enqueue(ctx, tlsConn); err != nil {
							tlsConn.Close()
						}
						return
					default:
						if err := tlsListener.Enqueue(ctx, tlsConn); err != nil {
							tlsConn.Close()
						}
						return
					}
				}(conn)
			}
		})

		g.Go(func() error {
			err := httpsServer.Serve(tlsListener)
			if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		})

		g.Go(func() error {
			err := livekitServer.Serve(livekitTLSListener)
			if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		})

		log.Info().Msg("running on https://" + global.S.Host + ":443 and http://" + global.S.Host + ":80")
		g.Go(func() error {
			<-ctx.Done()
			listener.Close()
			tlsListener.Close()
			livekitTLSListener.Close()
			httpsServer.Shutdown(context.Background())
			livekitServer.Shutdown(context.Background())
			httpServer.Shutdown(context.Background())
			return nil
		})
	} else {
		g.Go(server.ListenAndServe)
		log.Info().Msg("running on http://" + global.S.Host + ":" + port)

		g.Go(func() error {
			<-ctx.Done()

			groups.ShutdownEmbeddedLiveKit()

			// these are only opened once in main()
			if context.Cause(ctx) != restarting {
				global.End()
				search.End()
			}

			if err := server.Shutdown(context.Background()); err != nil {
				return err
			}
			if err := server.Close(); err != nil {
				return err
			}
			return nil
		})
	}

	return g.Wait()
}

func setupCheckMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/setup/") || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}

		if global.Settings.Domain == "" {
			http.Redirect(w, r, "/setup/domain", 302)
			return
		}

		if !pyramid.HasRootUsers() {
			http.Redirect(w, r, "/setup/root", 302)
			return
		}

		next.ServeHTTP(w, r)
	})
}

type connListener struct {
	addr      net.Addr
	conns     chan net.Conn
	closeOnce sync.Once
}

func newConnListener(addr net.Addr) *connListener {
	return &connListener{
		addr:  addr,
		conns: make(chan net.Conn, 32),
	}
}

func (l *connListener) Accept() (net.Conn, error) {
	conn, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (l *connListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.conns)
	})
	return nil
}

func (l *connListener) Addr() net.Addr {
	return l.addr
}

func (l *connListener) Enqueue(ctx context.Context, conn net.Conn) error {
	select {
	case l.conns <- conn:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
