# pyramid

**pyramid** serves as a wondrous furnace of communityzenship for your Nostr experience, enabling users to build and nurture vibrant communities through a hierarchical relay system. With powerful subrelay features, extensive optional configurations, and easy theming options, **pyramid** makes it effortless to create and manage personalized Nostr environments tailored to your personal or community's needs.

## introduction

if you have no idea of what pyramid is about, try reading [this guide](https://spatianostra.com/the-pyramid-community-relay/) and soon you'll be like ![](https://nostr.media/829bfab666cd2176312ae7548965e3334d08d44fbd4100c0a97bd829d70d114a.png)

## easy install

type this in a blank server you just rented:

```
curl -s https://raw.githubusercontent.com/fiatjaf/pyramid/refs/heads/master/easy.sh | bash
```

or watch [this](https://fevela.me/nevent1qvzqqqqqqypzqwlsccluhy6xxsr6l9a9uhhxf75g85g8a709tprjcn4e42h053vaqyd8wumn8ghj7urewfsk66ty9enxjct5dfskvtnrdakj7qgmwaehxw309aex2mrp0yh8wetnw3jhymnzw33jucm0d5hsqgzz6ft7cfafp3dw29cyewc4cqhv59cxn392vesfexg0szv73gl06czvu37k) instructive video:

https://github.com/user-attachments/assets/3eafa97c-a7a9-4fdc-b1ea-f466dae47634

## manual install

pick the latest tag at <https://github.com/fiatjaf/pyramid/releases> and download `pyramid-amd64` or `pyramid-arm64`:

```
mkdir -p pyramid && cd pyramid
wget https://github.com/fiatjaf/pyramid/releases/download/<version>/pyramid-amd64
mv pyramid-amd64 pyramid
chmod +x pyramid
HOST=127.0.0.1 PORT=3334 ./pyramid
```

while it is running, set the relay domain with a local API call (this only works while no domain has been configured yet -- after that you can edit the domain at the settings file at `data/settings.json`):

```
curl -X POST -d "domain=relay.example.com" http://127.0.0.1:3334/setup/domain
```

since you're listening on localhost, put it behind a reverse proxy (like nginx, Caddy or other) that does the TLS/HTTPS magic for you. with [Caddy](https://caddyserver.com) this is just:

```
pyramid.mydomain.tld {
	reverse_proxy 127.0.0.1:3334
}
```

you'll also have to setup the DNS records for `pyramid.mydomain.tld` (or whatever is your domain name, of course) so that it points to this machine you're running on.

finally stop running the pyramid process directly in your terminal and set it up so systemd runs it. a minimal systemd unit looks like this:

```
[Unit]
Description=pyramid relay
After=network.target

[Service]
User=pyramid
WorkingDirectory=/root/pyramid
ExecStart=/root/pyramid/pyramid
Restart=always
RestartSec=60
Environment=HOST=127.0.0.1 PORT=3334

[Install]
WantedBy=multi-user.target
```

## features

<img width="140" align="right" src="https://cdn.azzamo.net/bc8fdbccbd6914cf53edd87894addcf1acce3779dae37c90c93af98a2c1baf67.png" />

- **easy install**
  - a single-line install setup and no need to fiddle with configuration files
  - **easy update**: just click a button in the settings page to get the latest release.
  - if you can buy VPS access you can setup one of these
  - lean resource usage: because this is not javascript it will work in the cheapest possible server you can get

<img width="600" align="left" src="https://github.com/user-attachments/assets/9162cd0f-f442-45f6-a505-f1771e6b5ab4" />

- **hierarchical membership system**
  - members can invite other members, up to a configurable number of invites
  - every member is responsible for all its children and descendants, and can decide to kick them out anytime
  - a log of invites and drops is kept for rebuilding state and clarifying confusions
  - a member can be invited by more than one parent at the same time, safeguarding them from despotic future drops
  - a self-organizing system that can scale relay membership to thousands
  - anyone can leave anytime, breaking their links in the ladder
  - adding and dropping can be done through the web UI or using standard relay management tools
  - two-step standardized invite codes interface combined with event-based join requests also works
  - non-members can sign into the relay homepage and request to join, members can approve or deny these requests
  - a second root member can be added, creating a separate invite tree

<br clear="all">

<img align="right" width="400" src="https://github.com/user-attachments/assets/f53b7e34-6be1-45be-802a-fa17df3a4b7f" />
<img align="right" width="400" src="https://github.com/user-attachments/assets/9b3979a3-4ab5-4723-8df2-696c74fd83c3" />
<img align="right" width="400" src="https://github.com/user-attachments/assets/7f2d9bb0-505b-475c-b75e-0bca843f9831" />

- **custom-featured multi-relays**
  - each relay listens in its own HTTP path and can be treated as completely independent
    - some are useful for members, others are useful for externals, others are like services an inner group of a community can provide to its external members
    - storage is shared in a single memory-mapped file for very fast access and automatic disk-saving deduplication, but indexes are independent so there is no risk of mixing events
    - pin a note to the top of any relay's feed for announcements, visible within compatible clients
  - _main_: the basic pyramid relay functionality
    - listens at the top-level path
    - only members can publish
    - also accepts zaps issued by relay members even though these are signed by zapper services
  - _internal_: a relay private to members of the hierarchy, both for reading and for writing
  - _favorites_: notes from external users manually curated by relay members through republishing chosen events
  - _inbox_: a safe inbox with protection against hellthreads and spam, with
    - filtering out anyone outside the extended (2-level) social graph of relay members
    - custom bans invalidate specific users and their social graph
    - optional proof-of-work requirements
  - _popular_: notes from external users automatically curated by relay members based on reactions and interactions
  - _uppermost_: only the notes most loved by a higher percentage of relay members
  - _moderated_: a multi-use relay open to the public, but for which pyramid members have to approve each post manually
  - _personal_: a relay in which only each member can read their own notes, i.e. a personal note-taking service
  - _bookmarks_: a per-user bookmarking relay
    - each member gets a private database, only readable by themselves after NIP-42 auth
    - a read-only `/all` subpath aggregates public bookmarks from all members, configurable as public, members-only or disabled

<br clear="all">

<img align="left" width="400" src="https://github.com/user-attachments/assets/9bb08e0d-29b7-48dc-817a-c5a06c2418bb" />

- **extensive optional configurations**
  - almost everything is configurable from the UI
  - from relay metadata to numeric settings, for both the main relay and for all sub-relays
  - allow or disallow event kinds for custom operation
  - even the path under which each sub-relay listens can be (dangerously) changed
  - owners can enable full NIP-50 search and event validation
  - smart defaults allow you to get started easily and learn later
  - some settings can be configured using standard relay management tools
  - everything kept in a JSON file that can be edited manually
  - monitor system usage and connections

<br clear="all">

- **easy theming options**
  - default looks with dark/light toggle by default
  - the relay owner can opt out of that and pick some crazy colors and fonts
  - themed appearances are presented to whoever is visiting the webpages

<div align="center"><img width="600" src="https://github.com/user-attachments/assets/f6986613-faa7-4857-a447-ad4ed2d8a8ef" /></div>
<div align="center"><img width="600" src="https://github.com/user-attachments/assets/a618f2ce-96b2-4e2d-a4b9-ad2876aedd41" /></div>
<div align="center"><img width="600" src="https://github.com/user-attachments/assets/ae238bcf-6908-49af-adad-52455871b074" /></div>

## services
- **groups**
  - members can create groups and they become admins of such groups
  - non-pyramid members can join these groups, provided that their admins allow
  - groups can be private, in which case messages will only be shown to members of each group
  - invite code functionality also supported
  - pyramid root admin can see all the groups and moderate them
  - integrated livekit server for audio and video chats

- **statistics**
  - each member can view their own event count by kind, with a chart displaying usage trends on their account page
  - usage statistics for the main relay and all subrelays are viewable to members on a dedicated stats tab

- **community-linked NIP-05 nostr user addresses**
  - each member can claim their own user address by visiting the homepage

- **NIP-34 GRASP support**
  - embedded grasp git server, repositories announced on the main relay can be cloned/pushed over nostr

- **NIP-50 search**
  - optional full-text search over the main relay, with configurable languages and streaming reindex page

- **negentropy sync**
  - fetch missing events from any remote relay
  - publish missing events to any remote relay

- **blossom media server**
  - available only for members
  - relay owner can set predetermind upload limits per member
  - relay members can view and delete their own media
  - relay owner can manage blobs through the included ftp(stfp) server

- **streaming server**
  - members can livestream through pyramid from nostr streaming clients

- **premium content**
  - each member can keep a list of "subscribers"
  - notes published as 'protected' are served only to the subscribers on the list
  - this system can be integrated with a 3rd party payment processor of any kind

- **nsite static hosting**
  - hosts static sites from nsite manifests stored in the relay, using blobs from the blossom server
  - sites served at subdomains of a configured domain

- **operator key-shard backup**
  - pomegranate operator service for FROST key shard management
  - google login for shard recovery and erasure, optional members-only or web-of-trust registration filter

- **imgproxy image resizing**
  - embedded imgproxy server for on-the-fly resizing, converting and caching remote images
  - per-member HMAC tokens, secret issued after NIP-98 auth

- **link preview**
  - dufflepud-compatible `/link/preview` endpoint returning title, description and image for URLs
  - per-member tokens or allowed-domains list

- **scheduled notes**
  - accept future-dated events on the main relay, hold them in a separate store and publish automatically when due
  - follows this [half-standard](https://nostrhub.io/naddr1qvzqqqrcvypzqwlsccluhy6xxsr6l9a9uhhxf75g85g8a709tprjcn4e42h053vaqqjrxcenve3kxwfh95ur2cny956r2wpk94snwetr95cnxdnzvvmxzwrzxqmrqexy0d2)

## community

join the group of users at `pyramid.fiatjaf.com'Tnq7x2ZTgrPZWFrC` ([grimoire](https://grimoire2.netlify.app/run?cmd=chat%20pyramid.fiatjaf.com%27Tnq7x2ZTgrPZWFrC), [Nostrord](https://web.nostrord.com/?relay=pyramid.fiatjaf.com&group=Tnq7x2ZTgrPZWFrC)) to talk about your experience or complain about things.
