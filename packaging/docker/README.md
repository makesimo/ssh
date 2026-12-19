# Docker Deployment

This directory provides two Docker Compose templates for running SSH Gateway:

- `docker-compose.yml`: standalone container with persistent storage. Web administration binds to `127.0.0.1:8080` on the host by default.
- `docker-compose.zerotrust.yml`: recommended internet-facing stack combining **Caddy** (automatic HTTPS + WebSocket support) and **Authelia** (zero-trust portal with Passkey / Face ID / Touch ID / Windows Hello and TOTP). SSH Gateway stays isolated on an internal Docker network with no direct public ports.

## Option 1: Basic standalone container (LAN / SSH tunnel / existing proxy)

```bash
cd packaging/docker
cp .env.example .env
docker compose up -d --build
```

Read the initial administrator password from the first startup log:

```bash
docker compose logs ssh-gateway
```

Open `http://127.0.0.1:8080` (or forward it over SSH). Data is stored in the `ssh_gateway_data` Docker volume.

## Option 2: Recommended internet-facing zero-trust stack (Caddy + Authelia)

### 1. Prepare DNS

Point two DNS A/AAAA records to your server's public IP:

- `ssh.example.com` (SSH Gateway)
- `auth.example.com` (Authelia login portal)

Ensure ports `80` and `443` are open in your host and cloud firewalls so Caddy can issue and renew TLS certificates automatically.

### 2. Configure environment and Authelia

```bash
cd packaging/docker
cp .env.example .env
cp authelia/configuration.yml.example authelia/configuration.yml
cp authelia/users_database.yml.example authelia/users_database.yml
```

1. Edit `.env` and set `GATEWAY_DOMAIN` and `AUTHELIA_DOMAIN`.
2. Edit `authelia/configuration.yml`:
   - Replace `example.com`, `ssh.example.com`, and `auth.example.com` with your domains.
   - Replace all three `CHANGE_ME_...` secrets with random 64-character strings:
     ```bash
     docker run --rm authelia/authelia:4.39 authelia crypto rand --length 64 --charset alphanumeric
     ```
3. Edit `authelia/users_database.yml` and replace the placeholder password hashes:
   ```bash
   docker run --rm -it authelia/authelia:4.39 authelia crypto hash generate argon2
   ```
4. Protect local secret files:
   ```bash
   chmod 600 .env authelia/configuration.yml authelia/users_database.yml
   ```

### 3. Start the stack

```bash
docker compose -f docker-compose.zerotrust.yml up -d --build
docker compose -f docker-compose.zerotrust.yml logs ssh-gateway
```

Open `https://ssh.example.com` from a PC or mobile browser:

1. Complete Authelia authentication and enroll a Passkey (iPhone Face ID, Android fingerprint, Mac Touch ID, Windows Hello, or cross-device QR scan) or TOTP authenticator.
2. Sign in to SSH Gateway with the initial administrator password and change it immediately.

### Sharing access with teammates

1. Add a user entry under `ssh-users` in `authelia/users_database.yml` and restart Authelia (`docker compose -f docker-compose.zerotrust.yml restart authelia`). They enroll their own Passkey/TOTP on first login.
2. In SSH Gateway, create a non-admin Web user and grant access only to their required servers. Target passwords and private keys remain hidden on the gateway.
3. To revoke access, disable or remove the user in both Authelia and SSH Gateway.

### Optional: SSH relay port (`2222`) and mutual TLS (mTLS)

- By default, `docker-compose.zerotrust.yml` sets `GATEWAY_SSH_LISTEN=127.0.0.1:2222` so only WebSSH is reachable from the internet. If external SSH clients or AI agents need direct relay access, set `GATEWAY_SSH_LISTEN=0.0.0.0:2222`, publish port `2222`, and restrict access with firewall rules plus per-target source IP allowlists and expiring relay credentials.
- To layer mutual TLS (client certificates) on top of Authelia for high-sensitivity deployments, mount your private client CA certificate into Caddy and uncomment the `tls { client_auth ... }` block in `Caddyfile`. Keep Caddy's public Let's Encrypt server certificate so mobile browsers (iOS Safari and Android Chrome) only need the client `.p12` bundle.

## Backup and upgrade

Back up the `ssh_gateway_data` volume (or create an encrypted backup in SSH Gateway) and your `authelia/` configuration directory before upgrading:

```bash
docker compose -f docker-compose.zerotrust.yml build --pull ssh-gateway
docker compose -f docker-compose.zerotrust.yml up -d
```

After restarting SSH Gateway with master-password encryption enabled, unlock the vault through the HTTPS web interface.
