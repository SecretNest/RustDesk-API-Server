# RustDesk API Server

An unofficial, open-source API server for self-hosted [RustDesk](https://github.com/rustdesk/rustdesk). It lets the stock RustDesk client log in to an account, sync a personal address book, and list all of your own devices — features that otherwise need RustDesk Server Pro.

> This project is not affiliated with, endorsed by, or supported by RustDesk or Purslane Ltd. "RustDesk" is their trademark and is used here only to describe compatibility. If you need the full feature set or commercial support, buy [RustDesk Server Pro](https://rustdesk.com/pricing).

## What it does

- **Account login** with a user name and password.
- **Personal address book**: devices, tags, aliases, and notes, synced across every client you log in to.
- **My devices**: every device logged in to your account appears in the client's device list, ready to connect.
- **Multiple users**, each with a private address book and device list.
- **A web page** where every user manages their address book and devices, and administrators manage users.
- One Docker image (amd64 and arm64), one SQLite file, no other services.

Not included: OIDC / single sign-on, two-factor login, shared address books, device groups, strategies, audit logs, session recording uploads, and a web client. The client's calls for those features get a harmless empty answer.

Written against the API calls made by RustDesk client 1.5.5. Other versions may call endpoints this server does not know; please open an issue if one misbehaves.

## Quick start

You need a working self-hosted RustDesk server (`hbbs` and `hbbr`) first. This project adds the API server next to it.

> **Use an `hbbs` that offers the secure TCP key exchange.** The official open-source `hbbs` does not, and with it every connection from a logged-in client fails with `Failed to secure tcp: deadline has elapsed`. We recommend our fork, [SecretNest/rustdesk-server](https://github.com/SecretNest/rustdesk-server). See [The hbbs you need](#the-hbbs-you-need).

```bash
docker run -d --name rustdesk-api-server \
  --restart unless-stopped \
  -p 21114:21114 \
  -v rustdesk-api-data:/data \
  -e RDAPI_ADMIN_PASSWORD='choose-a-long-password' \
  ghcr.io/secretnest/rustdesk-api-server:latest
```

Or with Docker Compose:

```yaml
services:
  rustdesk-api-server:
    image: ghcr.io/secretnest/rustdesk-api-server:latest
    restart: unless-stopped
    ports:
      - "21114:21114"
    volumes:
      - rustdesk-api-data:/data
    environment:
      RDAPI_ADMIN_PASSWORD: choose-a-long-password

volumes:
  rustdesk-api-data:
```

Then:

1. Open `http://<server>:21114/admin` and log in as `admin` with the password you set. If you did not set one, a random password is printed once in the container log (`docker logs rustdesk-api-server`); change it right after logging in, because logs are often kept and forwarded. Setting `RDAPI_ADMIN_PASSWORD` avoids putting a password in the log at all.
2. Add a user for each person.
3. In the RustDesk client, open **Settings → Network → ID/Relay server** and set **API server** to this server's address (see below), then log in from **Settings → Account**.

The image is also published to Alibaba Cloud Container Registry for users in mainland China.

## Pointing the client at the server

- If the API server runs on the same host as `hbbs` and listens on port 21114, you can leave the client's **API server** field empty: the client defaults to `http://<ID server>:21114`.
- Otherwise enter the full address, for example `https://rustdesk-api.example.com`.
- The client removes `:21114` from an `https://` address. Behind an HTTPS reverse proxy, serve the API on port 443.

## HTTPS

**This server speaks plain HTTP only.** Passwords and access tokens cross the network in clear text unless you put it behind something that terminates TLS. Do that whenever the server is reachable from outside a network you fully trust.

nginx:

```nginx
server {
    listen 443 ssl;
    server_name rustdesk-api.example.com;

    ssl_certificate     /etc/ssl/rustdesk-api.example.com/fullchain.pem;
    ssl_certificate_key /etc/ssl/rustdesk-api.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:21114;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

When a reverse proxy runs on the same host, publish the container port on the loopback interface only: `-p 127.0.0.1:21114:21114`.

Cloudflare Tunnel: add a public hostname to your tunnel with the service set to `http://localhost:21114` (or `http://rustdesk-api-server:21114` when `cloudflared` shares a Docker network with the container).

## Configuration

| Environment variable | Default | Description |
|---|---|---|
| `RDAPI_LISTEN` | `:21114` | Address to listen on. |
| `RDAPI_DATA_DIR` | `/data` | Directory that holds the SQLite database. |
| `RDAPI_ADMIN_USERNAME` | `admin` | Name of the first administrator. Used only when the database has no users. |
| `RDAPI_ADMIN_PASSWORD` | random | Password of the first administrator, 8 to 72 bytes. Used only when the database has no users. |
| `RDAPI_MAX_PEERS_PER_AB` | `0` | Maximum number of devices in one address book. `0` means unlimited. |

## Data and backups

Everything is stored in `/data/rustdesk-api-server.db`. To back up, stop the container first and then copy the volume. Copying the files while the server is running can produce a backup that does not open.

A named volume and a host directory mounted at `/data` both work without preparation. The container starts as root only to look at who owns `/data`, then gives up root before it opens the database or the network port:

- If a regular user owns the directory, the server runs as that user, so the files in a host directory stay yours.
- If root owns it (Docker creates a missing host directory that way), the directory is handed to the unprivileged user 65532 and the server runs as that user.
- If you start the container with `--user <uid>:<gid>` (or `user:` in Compose), the server runs as that user from the start and never has root. The directory must then be writable by that user.

If you drop all capabilities from the container, keep `CHOWN`, `SETUID`, and `SETGID`, or use `--user`.

## Administration

The web page at `/admin` is for every user, not only administrators. Log in with the same user name and password as in the RustDesk client to:

- see and manage your address book: add a device by its RustDesk ID, edit its name, tags, and note, delete entries, and add, rename, recolor, or delete tags. It is the same address book the client uses, so the client shows the changes after it refreshes;
- see the devices on your account and remove one from it;
- change your password.

Administrators also get two more sections: **Users** (add users, set passwords, disable or delete users) and **All devices** (see, unbind, or delete any device; the table also shows when a login could not claim a device). Changing a password or disabling a user signs them out everywhere.

## How devices are listed

Every RustDesk client that has this server as its API server reports its ID and basic system details, without logging in. A device is attached to an account when someone logs in to that account on it, and from then on it appears in that account's device list. Devices nobody has logged in on are visible only to administrators.

A device record follows the installation that registered its ID. If a machine keeps its RustDesk ID across an operating system reinstall, log in to the same account on it again and the record follows the new installation. If the ID is attached to a different account, the login itself still succeeds but the device is not added to the list; the admin page shows a notice on that device, and an administrator has to unbind or delete it first.

## Security notes

- Use HTTPS in front of the server (see above).
- The lock is per user name, so anyone who can reach the server can keep a known name locked out by failing logins on purpose. Give the first administrator a name that is not `admin` (`RDAPI_ADMIN_USERNAME`) if the server is reachable by people you do not trust.
- Five failed logins in a row lock a user name for five minutes. Wrong guesses at the current password on the change-password form count toward the same limit.
- A session ends on logout, on password change, when the user is disabled or deleted, when the same user logs in again on the same device, and after 180 days without use.
- Device registration is unauthenticated by design of the RustDesk protocol. Anyone who can reach the server can create device records, including for an ID that is not theirs, but cannot attach one to an account without that account's password. Logging in on the real device reclaims its ID from such a record. Device IDs are limited to 32 letters, digits, `_`, and `-`, and reported details are cut to 256 bytes each; the number of records is not limited. Unclaimed records are visible only to administrators, who can delete them.

## The hbbs you need

**The problem.** With the official open-source `hbbs`, a client that is logged in to this server cannot connect to anything. Every outgoing connection fails after about 18 seconds with `Failed to secure tcp: deadline has elapsed`, on the LAN or over the internet, direct or relayed. Logging out makes connections work again.

**The cause.** It comes from the RustDesk client and `hbbs`, not from the API server. A client that has both a server key and an access token waits for `hbbs` to start a key exchange on the TCP connection before it sends the connection request, so that the token does not cross the network in clear text. The official open-source `hbbs` never sends it; the `hbbs` in RustDesk Server Pro does. No setting of this API server can change that, because the client decides by itself. See [rustdesk/rustdesk discussion 12470](https://github.com/rustdesk/rustdesk/discussions/12470).

**The fix: use [SecretNest/rustdesk-server](https://github.com/SecretNest/rustdesk-server).** It is our fork of the official server, and its `hbbs` offers the key exchange. Why this one:

- It follows the current upstream code (1.1.17 at the time of writing) and changes one behavior only. The change is upstream pull request [#706](https://github.com/rustdesk/rustdesk-server/pull/706), which has tests and which upstream has not merged.
- Clients that are not logged in, and older clients, keep working as before.
- It is a drop-in replacement. Commands, ports, and data files are the same, and it uses your existing `id_ed25519` key pair, so the Key configured in your clients stays valid.
- Images for amd64 and arm64 are on GHCR and on Alibaba Cloud Container Registry.
- We run it in production together with this API server.

To switch, change the image of your `hbbs` and `hbbr` containers and recreate them:

```yaml
services:
  hbbs:
    image: ghcr.io/secretnest/rustdesk-server:latest   # was rustdesk/rustdesk-server
    command: hbbs -r rustdesk.example.com:21117
    volumes:
      - ./rustdesk-server:/root
    ports:
      - "21115:21115/tcp"
      - "21116:21116/tcp"
      - "21116:21116/udp"
    restart: unless-stopped
  hbbr:
    image: ghcr.io/secretnest/rustdesk-server:latest
    command: hbbr
    volumes:
      - ./rustdesk-server:/root
    ports:
      - "21117:21117/tcp"
    restart: unless-stopped
```

The fork is licensed under AGPL-3.0 like the official server, and is not affiliated with RustDesk. Other servers that offer the key exchange work too, including RustDesk Server Pro.

Turning on **Use WebSocket** in the client does not help.

**A password is still asked for.** Logging in to the same account on two devices does not let one control the other without a password. The RustDesk client authenticates a connection with the device's password or a click on the controlled side, never with the account. Set a permanent password on the device and let the client remember it.

## Troubleshooting

**`unable to open database file` at startup (version 0.1.0).** The data directory is not writable by the container's user. Upgrade to 0.1.1 or later, which adapts to the directory's owner, or run `chown 65532:65532` on the host directory.

**`data directory /data is not writable by this process`.** The message names the user the server runs as. Make the directory writable by that user, or start the container as the directory's owner with `--user`.

## Building from source

Docker is the only requirement; `scripts/go` runs the Go toolchain in a container.

```bash
scripts/go test ./...
docker build --target runtime -t rustdesk-api-server:dev .
```

## License

[MIT](LICENSE). This is an independent implementation written against the behavior of the open-source RustDesk client; it contains no RustDesk code.
