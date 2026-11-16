# SSH Gateway

A lightweight SSH bastion for managing servers, terminals, and remote files. Give AI tools or SSH clients separate relay credentials without sharing the target server's original password or private key.

- WebSSH terminals, remote file editing, uploads, and downloads.
- Server accounts, tags, user permissions, and source IP restrictions.
- Local and reverse port forwarding, diagnostics, and bulk import.
- Encrypted backups, credential encryption using the administrator password, and light/dark themes.

In WebSSH, right-click a file or folder to copy its name or full path, or rename it in a dialog. The file tree also has a **Delete** button; deleting a directory requires confirmation and recursively removes its contents. Opening WebSSH again on the same device restores your file and preview tabs for that login and connection. Only paths and the active tab are remembered, so save edits before leaving.

Use **System settings → Import machines** to paste connection details with automatic format detection. Key=value text accepts one machine per line, alongside SSH config and project JSON:

```text
host=192.0.2.10 port=22 user=deploy authType=password password=example-only title="Demo server" slug=demo-sg
```

The fields can appear in any order. Port defaults to 22 and authentication to `password`; `title` sets the machine name. The optional `slug` is a machine identifier of up to 24 ASCII letters, digits, underscores, dots, or hyphens, starting with a letter or digit. New relay usernames include it and the bound target account, for example `relay-demo-sg-deploy-<random suffix>`; without it, they use the hostname or IP. Editing the identifier keeps existing relay usernames unchanged. Quote values containing spaces. Unquoted passwords retain characters such as `!`, `#`, `$`, `=`, and backslashes without shell expansion. Inside quoted values, escape the matching quote or a backslash with a backslash. Review the parsed fields, complete any missing credentials, and verify the host fingerprint before importing. Up to 200 machines can be added at once; existing machines are skipped rather than overwritten.

## Download and run

[Download](https://davidkeith2018.github.io/ssh-gateway/#downloads) a package for your system. No Go, Node.js, or compilation is required.

- **Windows portable:** extract the ZIP and run `ssh-gateway-desktop-windows.exe`.
- **Desktop installer:** install the app, open SSH Gateway, and set an administrator password.
- **Linux server:** extract the archive and run:

```bash
./ssh-gateway-server serve
```

Open `http://127.0.0.1:8080` and use the initial administrator password printed in the startup log. Add a server, verify its fingerprint, and configure relay credentials and allowed sources.

Windows desktop requires Microsoft WebView2. If it is already installed, no runtime installation is needed. If missing, run the included `MicrosoftEdgeWebview2Setup.exe` separately. App setup does not download or install WebView2 automatically.

The Linux server listens on localhost by default and stores data in `./data`. Keep the gateway, its data, and backups separate from systems that should only receive relay access.

[Website](https://davidkeith2018.github.io/ssh-gateway/) · [Quick start](https://davidkeith2018.github.io/ssh-gateway/#start) · [Platforms](https://davidkeith2018.github.io/ssh-gateway/#platforms)
