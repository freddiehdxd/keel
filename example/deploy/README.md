# Deploying a Keel site

One Linux server runs many sites. Nginx is the only thing the internet can
reach; each site is one Go binary that listens on 127.0.0.1, with Postgres
and Redis beside it.

These files assume a current Debian or Ubuntu with systemd, Nginx,
PostgreSQL 16 or later and Redis 7 or later. Nothing in them depends on an
exact version.

## The naming scheme

Pick a short name for the site, lower-case, for example `mysite`, and a port
that no other site on the server uses. Everything the site owns on the
server carries the name:

| What | Where |
|------|-------|
| Linux user and group (no login) | `mysite` |
| Releases and the current one | `/srv/mysite/releases/<time>/server`, `/srv/mysite/current` |
| Settings (secrets) | `/etc/mysite/env` |
| systemd units | `mysite.socket`, `mysite.service` |
| Nginx server block | `/etc/nginx/sites-available/mysite.conf` |
| Logs | `journalctl -u mysite.service`, `/var/log/nginx/mysite.*.log` |
| Database and its role | `mysite` |
| Port on 127.0.0.1 | one per site: 8101, 8102, ... Keep the list in one place. |

Put the name, the domain, the port and the SSH login in `deploy/deploy.env`
(copy `deploy.env.example`). Then

```powershell
go run ./cmd/dev deploy-files
```

writes the site's own Nginx, systemd and sudoers files into `deploy/out/`,
with the name, domain and port filled in.

## Once per server

1. Install the packages: `nginx`, `postgresql`, `redis-server`, `curl`
   (the deploy uses it to ask the site whether it is ready),
   `postgresql-client` (for backups) and, for a site with video, `ffmpeg`.
2. Copy `keel-http.conf`, `keel-proxy.conf` and `cloudflare-realip.conf`
   from `deploy/out/` to `/etc/nginx/snippets/`, and add one line inside the
   `http { }` block of `/etc/nginx/nginx.conf`, **before** the line
   `include /etc/nginx/sites-enabled/*;` (the sites use the log format this
   file defines):

   ```
   include /etc/nginx/snippets/keel-http.conf;
   ```

   The `nginx.conf` that Debian and Ubuntu install already has `gzip on;`.
   If yours does not, add it there.

   On a server none of whose sites is behind Cloudflare, remove the
   `cloudflare-realip.conf` line from `keel-http.conf`.
3. Create a login for deploying, with your SSH key, for example `deploy`.

When Cloudflare changes its address ranges, run
`go run ./cmd/dev cloudflare-ips`, copy the new `cloudflare-realip.conf` to
the server and reload Nginx.

## Once per site

As root on the server, with `mysite` replaced by the site's name:

```
adduser --system --group --no-create-home mysite
install -d -o deploy -g mysite -m 0755 /srv/mysite /srv/mysite/releases
install -d -o root -g mysite -m 0750 /etc/mysite
sudo -u postgres createuser --createdb mysite
sudo -u postgres createdb -O mysite mysite
```

(`--createdb` lets the weekly restore test make its scratch database. To
keep the site's own role from creating databases, leave it out and set
`BACKUP_RESTORE_DATABASE_URL` to a role that may.)

Give the database role a password (`\password mysite` in `psql`) and write
the site's settings to `/etc/mysite/env`, one `NAME=value` per line, then
`chown root:mysite /etc/mysite/env && chmod 640 /etc/mysite/env`. Start from
`.env.example`; on a server you need at least `SITE_URL`, `PORT` (the site's
port), `DATABASE_URL`, `REDIS_URL`, `REDIS_KEY_PREFIX`, `MAIL_FROM` and the
`SMTP_` settings, the Turnstile keys, the `R2_` settings and
`AUTH_SECRET_KEY`. Set `BACKUP_R2_BUCKET` too: a deploy takes a backup
before it migrates and stops if it cannot.

Install the files from `deploy/out/`:

```
cp mysite.socket mysite.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now mysite.socket
systemctl enable mysite.service

visudo -cf mysite-deploy.sudoers && install -m 0440 mysite-deploy.sudoers /etc/sudoers.d/mysite-deploy

cp mysite.conf /etc/nginx/sites-available/
ln -s /etc/nginx/sites-available/mysite.conf /etc/nginx/sites-enabled/
```

### TLS: pick one

Nginx does not get certificates by itself. `mysite.conf` has both options;
keep one.

- **Behind Cloudflare: an origin certificate.** In the Cloudflare dashboard,
  SSL/TLS, Origin Server, create a certificate for the domain. Save it and
  its key as `/etc/ssl/mysite/origin.pem` and `origin.key` (`chmod 600` the
  key). Set the SSL mode to "Full (strict)". The certificate lasts for
  years and needs no renewal. It is trusted only by Cloudflare, which is the
  only thing that should connect: also allow ports 80 and 443 from
  Cloudflare's ranges only in the server's firewall.
- **Visitors connect directly: Let's Encrypt.** Install `certbot`, make the
  folder `/var/www/letsencrypt`, start with the HTTP server block only, and
  run:

  ```
  certbot certonly --webroot -w /var/www/letsencrypt -d example.com
  ```

  Then switch the two `ssl_certificate` lines in `mysite.conf` to the
  Let's Encrypt ones. certbot installs a timer that renews by itself; add a
  hook so Nginx picks the new certificate up:

  ```
  echo 'systemctl reload nginx' > /etc/letsencrypt/renewal-hooks/deploy/reload-nginx.sh
  chmod +x /etc/letsencrypt/renewal-hooks/deploy/reload-nginx.sh
  ```

Then `nginx -t && systemctl reload nginx`.

## Deploying

From the site's folder on your own machine:

```powershell
go run ./cmd/dev deploy
```

It does these steps in order and stops at the first one that fails:

1. Builds the Linux binary, with the assets and migrations inside it.
2. Uploads it to `/srv/mysite/releases/<time>/server`.
3. **Takes a database backup** with the new binary. Migrations only go
   forward, so if the backup fails the deploy stops here, before the site's
   migrations run. (The backup's own small table is created first if it is
   missing; nothing else has changed.)
4. Applies the migrations.
5. Points `/srv/mysite/current` at the new release and restarts the
   service. systemd keeps the socket open while the new binary starts, so
   requests that arrive in that moment wait and are then served: none is
   dropped.
6. Checks `/readyz`. If the restart fails or the new release fails its
   readiness check, deploy switches back to the previous release when one
   exists, restarts it and checks `/readyz` again. The database stays
   migrated, so keep migrations compatible with the previous release
   (add first, remove in a later release).
7. Removes all but the five newest releases.

The first deploy of a site that has no backups set up yet needs
`--skip-backup`. Use it knowingly.

After the first deploy, sign up on the site, then make yourself an admin:

```
sudo systemd-run --wait --pipe -p User=mysite -p EnvironmentFile=/etc/mysite/env -p Environment=KEEL_ENV=production /srv/mysite/current/server make-admin you@example.com
```

## Going back

The binary of an earlier release can be made current again by hand
(`ln -sfn`, then `systemctl restart mysite.service`). It starts on the
database as it is now, and says so in its log; it works only if nothing it
uses was removed. Migrations are not undone. When a migration
itself was the mistake, write a new migration that corrects it, or restore
the backup the deploy took.

## Backups and the restore test

With `BACKUP_R2_BUCKET` set, the site backs its database up every night to
a private bucket, keeps 14 daily and 8 weekly backups, restores the newest
one into a scratch database once a week to prove it works, and alerts
(`ALERT_EMAIL`) when a backup is more than 26 hours old or a restore test
fails. New schedules wait 26 hours before the first restore and age
checks, allowing time for the first 02:30 UTC backup to finish. Restarting
the service preserves the deadline. When no good backup exists, the
hourly check alerts and the weekly check skips the restore.

To run either operation manually, use

```
server backup
server restore-check
```

(run them the way `make-admin` is run above). To restore for real, download
the newest object under `backups/<site>/` from the bucket and run
`pg_restore --clean --if-exists --no-owner -d <database> <file>` with the
site stopped. Backups are not encrypted by the site; they rely on the bucket
being private and its key being kept safe.

## Monitoring

`/metrics` is in the Prometheus text format and is readable only from the
server itself (Nginx answers 404 for it), or from elsewhere with
`METRICS_TOKEN`. `/healthz` says the process is up; `/readyz` says the
database and Redis answer.

## Not checked on a real server

These files were written and tested by parts (the deploy steps against a
stand-in for SSH, a restart on a held socket on Linux with no dropped
requests), but they have not been run end to end on a server. Run
`nginx -t` and `systemd-analyze verify mysite.service` after installing
them, and do the first deploy on a site nobody depends on yet.
