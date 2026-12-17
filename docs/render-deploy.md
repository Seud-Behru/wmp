# Deploy WMP to Render

## One-click Blueprint (recommended)

1. Push `main` (includes `render.yaml` + `Dockerfile`).
2. Open [Render Dashboard](https://dashboard.render.com) → **New** → **Blueprint**.
3. Connect the **Seud-Behru/wmp** repo and select branch `main`.
4. Render creates:
   - **wmp-db** — managed Postgres
   - **wmp-api** — web service (Docker)
   - **wmp-worker** — background worker (Docker)
5. Before / during first deploy, set these **Environment** values on **wmp-api** (secrets and deployment URL are marked `sync: false`; the Blueprint defaults `MAIL_PROVIDER` to `appsscript`):

| Key | Example |
|-----|---------|
| `CORS_ORIGINS` | `https://wmp-front-end-five.vercel.app` |
| `MAIL_PROVIDER` | `appsscript` (Blueprint default; `brevo` or `smtp` are also supported) |
| `APPS_SCRIPT_URL` | Full Google Apps Script Web App URL ending in `/exec` |
| `MAIL_API_KEY` | Shared secret token checked by Apps Script; use the Brevo API key only with `MAIL_PROVIDER=brevo` |
| `MAIL_FROM_NAME` | `WMP` |
| `SMTP_HOST` | your provider host (e.g. `smtp.resend.com` or Gmail SMTP) |
| `SMTP_USER` | SMTP username |
| `SMTP_PASSWORD` | SMTP password / API key |
| `SMTP_FROM` | `no-reply@yourdomain.com` (SMTP/Brevo only; Apps Script sends from its owner account) |
| `ADMIN_EMAIL` | Initial administrator email (required only when no ADMIN/OWNER exists) |
| `ADMIN_INITIAL_PASSWORD` | Temporary initial password (required only when no ADMIN/OWNER exists) |
| `ADMIN_NAME` | Initial administrator display name (required only when no ADMIN/OWNER exists) |

`JWT_SECRET` is auto-generated. `DATABASE_URL` is wired from **wmp-db**.

6. After deploy succeeds, open `https://wmp-api.onrender.com/health` and `/ready`.

### Google Apps Script mail relay

When using Apps Script:

1. Store the shared token in Apps Script **Project Settings → Script Properties** as `WMP_MAIL_TOKEN`.
2. Deploy the script as a **Web app**, executing as your account and allowing access to **Anyone**. Copy the full deployment URL (the `/exec` URL, not just `/exec` or the editor URL).
3. Set `MAIL_PROVIDER=appsscript`, `APPS_SCRIPT_URL` to that full URL, and `MAIL_API_KEY` to the same `WMP_MAIL_TOKEN` value on **wmp-api**. The API posts JSON with `token`, `to`, `subject`, and `body`; the script must return JSON `{"status":"success"}` after sending.
4. The Blueprint passes the same relay URL and token to **wmp-worker** for notification emails.

The Apps Script web app handler should follow this contract:

```javascript
function doPost(e) {
  try {
    const request = JSON.parse(e.postData.contents);
    const expectedToken = PropertiesService
      .getScriptProperties()
      .getProperty("WMP_MAIL_TOKEN");

    if (!expectedToken || request.token !== expectedToken) {
      return relayResponse({ status: "error", message: "unauthorized" });
    }

    MailApp.sendEmail({
      to: request.to,
      subject: request.subject,
      body: request.body,
    });
    return relayResponse({ status: "success" });
  } catch (error) {
    console.error("WMP mail relay failed");
    return relayResponse({ status: "error", message: "send_failed" });
  }
}

function relayResponse(value) {
  return ContentService
    .createTextOutput(JSON.stringify(value))
    .setMimeType(ContentService.MimeType.JSON);
}
```

After changing environment values, redeploy the services. If delivery fails, check **wmp-api → Logs** for `mailer_delivery_failed`, then inspect Apps Script **Executions**. Never put the shared token in source control or chat.

### APP_BASE_URL

Blueprint sets `APP_BASE_URL` from the service host. If cookies / redirects look wrong, set it explicitly to the public URL with scheme:

```text
APP_BASE_URL=https://wmp-api.onrender.com
```

(or your custom domain).

### Migrations

- **Paid plan:** `preDeployCommand` runs `/app/migrate ... up` before each release.
- **Free / if preDeploy is skipped:** open the **wmp-api** service → **Shell** and run:

```bash
/app/migrate -path /app/migrations -database "$DATABASE_URL" up
```

## Manual service setup (no Blueprint)

1. **New → PostgreSQL** → name `wmp-db`.
2. **New → Web Service** → repo `Seud-Behru/wmp` → **Docker**.
   - Health check path: `/health`
   - Docker command: `/app/wmp-api`
3. **New → Background Worker** → same repo/Dockerfile.
   - Docker command: `/app/wmp-worker`
4. Copy env vars from the table above; link `DATABASE_URL` from the Postgres instance.

## Frontend

Point the Vercel frontend API base URL to:

```text
https://wmp-api.onrender.com/api/v1
```

and set `CORS_ORIGINS` on the API to the exact Vercel origin (no trailing slash).

## Notes

- Free web services spin down after idle time; first request may be slow.
- Render injects `PORT`; the app binds to it automatically.
- Worker must stay up for email outbox + nightly penalty jobs.
