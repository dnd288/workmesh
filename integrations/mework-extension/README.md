# Workmesh Extension for Mework (`mezon-assistant`)

Bridge extension implementing **Mework Plugin API v1** to connect `mework` (`~/src/mezon-assistant`) with **Workmesh** (`:3090`) with zero edits to Mework core.

## What This Extension Does

1. **CRM / Mezon Intake → Workmesh (`POST <workmesh_url>/api/rooms`):**
   - Subscribes to `deal.created` and `deal.stage.changed` events via `Rules()`.
   - Routes project deals to `project-deal-proposal` (or resource/CV deals to `resource-cv-enrich`), attaching `mezonMessages[]` thread context and signing the request with `X-Workmesh-Signature`.
2. **Workmesh HITL Webhook → Mezon DM Approval Card (`pipeline: "workmesh_hitl"`):**
   - Handles incoming `ingress.WebhookRequest` payloads on `POST /api/v1/webhook` with `pipeline == "workmesh_hitl"`.
   - Verifies the `X-Workmesh-Signature` HMAC-SHA256 signature and tracks the `jobID ↔ roomID` correlation for DM card actions.
3. **DM Card Action Callbacks → Workmesh (`POST <workmesh_url>/api/webhooks/mework`):**
   - Registers `workmesh_approve` and `workmesh_rework` via `ctx.RegisterApprovalAction`.
   - Signs and posts `MeworkActionCallback` payloads back to Workmesh when a reviewer taps **Approve** or **Request Rework** in Mezon DM.

---

## Step 1 — Copy or Symlink Into `mezon-assistant`

Copy (recommended when running across WSL / separate hosts) or symlink **only the `workmesh/` subdirectory** (not `integrations/mework-extension/go.mod`):

```bash
# Option A: Copy (safe across WSL <-> Linux boundaries)
cp -r /home/mrdnd/src/workmesh/integrations/mework-extension/workmesh \
  ~/src/mezon-assistant/extensions/workmesh

# Option B: Symlink (same host)
ln -s /home/mrdnd/src/workmesh/integrations/mework-extension/workmesh \
  ~/src/mezon-assistant/extensions/workmesh
```

> **Note:** Check line 1 of `~/src/mezon-assistant/go.mod`. If the Go module path is not `mezon-assistant`, update the `mezon-assistant/...` imports at the top of `extensions/workmesh/pipeline.go` accordingly. Also verify `core.PluginManifest`, `eventbus.EventRule`, and `mezonbot.ApprovalRecord` struct field names match your local `mezon-assistant` revision.

---

## Step 2 — Register in `extensions/register.go` (3-Line Addition)

Add the package import and the 3-line registration call inside `extensions/register.go`:

```go
import (
	// ... existing imports ...
	"mezon-assistant/extensions/workmesh"
)

func RegisterAll(ctx extensions.Context) error {
	// ... existing extensions ...

	if err := workmesh.Register(ctx); err != nil {
		return err
	}

	return nil
}
```

Rebuild `mework`:

```bash
cd ~/src/mezon-assistant
go build ./...
```

---

## Step 3 — Configuration Fields (Environment Variables)

Configure the shared URL and HMAC secret on both `mework` and `workmesh`:

| Variable | Side | Default | Description |
| :--- | :--- | :--- | :--- |
| `WORKMESH_URL` | `mework` | `http://127.0.0.1:3090` | Workmesh HTTP base URL (use `http://100.76.162.19:3090` over Tailscale if `mework` runs on WSL). |
| `WORKMESH_HMAC_SECRET` | `mework` & `workmesh` | *(empty in `mework`; required in prod)* | Shared secret used for `X-Workmesh-Signature` HMAC-SHA256 signing & verification. |
| `MEWORK_WEBHOOK_SECRET` | `workmesh` / `mework` | Fallback to `WORKMESH_HMAC_SECRET` | Alternate env name honored by both Workmesh `config.Load()` and this extension. |
| `WORKMESH_MEWORK_URL` | `workmesh` | *(empty = disabled)* | Mework base URL where Workmesh POSTs `pipeline: "workmesh_hitl"` to `/api/v1/webhook`. |
| `WORKMESH_DEFAULT_PLAYBOOK` | `mework` | `project-deal-proposal` | Default playbook for CRM project deals. |
| `WORKMESH_RESOURCE_PLAYBOOK` | `mework` | `resource-cv-enrich` | Playbook used when `dealType` / `kind` indicates a resource/CV request. |
| `WORKMESH_REVIEW_BASE_URL` | `mework` | Same as `WORKMESH_URL` | Browser-reachable Workmesh URL included on DM review links (`?room=<id>`). |
| `WORKMESH_HTTP_TIMEOUT_SEC` | `mework` | `15` | HTTP client timeout in seconds for calls to Workmesh. |

---

## Webhook & HMAC-SHA256 Verification Notes

1. **Header format:** `X-Workmesh-Signature: sha256=<lowercase-hex>` computed as `HMAC-SHA256(secret, raw_json_body)`.
2. **Constant-time check:** `VerifySignature` accepts both `sha256=<hex>` and raw `<hex>`, decodes to 32 bytes, and compares with `crypto/hmac.Equal`.
3. **Mework Ingress Middleware:** In `internal/ingress/http.go` (`POST /api/v1/webhook`), call `workmesh.VerifyRequestSignature(secret, rawBody, r.Header)` before unmarshaling into `ingress.WebhookRequest` when `req.Pipeline == "workmesh_hitl"`.
4. **Security guard:** Leave `WORKMESH_HMAC_SECRET` non-empty whenever running across Tailscale (`x300` ↔ `wsl`). Requests failing verification are rejected without mutating Room or HITL approval state.
