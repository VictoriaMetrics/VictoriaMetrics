---
weight: 2
title: UI
description: "Built-in vmui-like UI for exploring anomaly detection results."
menu:
  docs:
    parent: "anomaly-detection"
    identifier: "vmanomaly-ui"
    weight: 2
    title: UI
tags:
  - metrics
  - enterprise
  - ui
aliases:
- /anomaly-detection/ui.html
- /anomaly-detection/ui
- /anomaly-detection/UI
- /anomaly-detection/UI/
---

## Introduction

{{< available_from "v1.26.0" anomaly >}} `vmanomaly` includes a built-in [vmui-like](https://docs.victoriametrics.com/victoriametrics/single-server-victoriametrics/#vmui) [UI](https://en.wikipedia.org/wiki/Graphical_user_interface) for exploring queries, comparing anomaly detection models, and tuning model or domain settings before production deployment.

![vmanomaly-ui-overview](vmanomaly-ui-overview.webp)

## Accessing the UI

The UI is available at `http://<vmanomaly-host>:8490` by default. Change the port with `server.port` in the [configuration file](https://docs.victoriametrics.com/anomaly-detection/components/):

```yaml
server:
  port: 8490

# other vmanomaly configuration sections, e.g. schedulers, models, reader, writer, etc.
```

For impactful parameters please refer to [optimize resource usage](#optimize-resource-usage) section of this page.

## Playgrounds

> [!TIP]
> For a prepared query, model, and schedule with expected results, try the [model-selection recipes](https://docs.victoriametrics.com/anomaly-detection/guides/model-selection/#steady-baseline-small-fluctuations).

Try the UI with preconfigured queries and models in the public VictoriaMetrics, VictoriaLogs, and VictoriaTraces playgrounds:

<div class="collapse-group mb-3">

{{% collapse name="Playground on VictoriaMetrics Datasource" %}}

<div class="position-relative mb-3">
  <button
    type="button"
    class="btn btn-primary btn-sm position-absolute top-0 end-0 m-2"
    style="z-index: 2;"
    onclick="document.getElementById('vmui-playground-vmanomaly-metrics')?.requestFullscreen?.()"
  >
    Fullscreen
  </button>

  <iframe
    id="vmui-playground-vmanomaly-metrics"
    title="VictoriaMetrics Anomaly Detection Playground (Metrics)"
    allow="fullscreen"
    loading="lazy"
    class="w-100 border rounded"
    style="height: 400px; background: white;"
    src="https://play-vmanomaly.victoriametrics.com/metrics/"
  ></iframe>
</div>

{{% /collapse %}}

{{% collapse name="Playground on VictoriaLogs Datasource" %}}

<div class="position-relative mb-3">
  <button
    type="button"
    class="btn btn-primary btn-sm position-absolute top-0 end-0 m-2"
    style="z-index: 2;"
    onclick="document.getElementById('vmui-playground-vmanomaly-logs')?.requestFullscreen?.()"
  >
    Fullscreen
  </button>

  <iframe
    id="vmui-playground-vmanomaly-logs"
    title="VictoriaMetrics Anomaly Detection Playground (Logs)"
    allow="fullscreen"
    loading="lazy"
    class="w-100 border rounded"
    style="height: 400px; background: white;"
    src="https://play-vmanomaly.victoriametrics.com/logs/"
  ></iframe>
</div>

{{% /collapse %}}

{{% collapse name="Playground on VictoriaTraces Datasource" %}}

<div class="position-relative mb-3">
  <button
    type="button"
    class="btn btn-primary btn-sm position-absolute top-0 end-0 m-2"
    style="z-index: 2;"
    onclick="document.getElementById('vmui-playground-vmanomaly-traces')?.requestFullscreen?.()"
  >
    Fullscreen
  </button>

  <iframe
    id="vmui-playground-vmanomaly-traces"
    title="VictoriaMetrics Anomaly Detection Playground (Traces)"
    allowfullscreen
    allow="fullscreen"
    loading="lazy"
    class="w-100 border rounded"
    style="height: 400px; background: white;"
    src="https://play-vmanomaly.victoriametrics.com/traces/"
  ></iframe>
</div>

{{% /collapse %}}

</div>

## Authentication

> [!TIP]
{{< available_from "v1.29.2" anomaly >}} You can proxy connection settings to UI, defined in [reader](https://docs.victoriametrics.com/anomaly-detection/components/reader/#config-parameters) section of the configuration file, so that UI can connect to the data sources with the same settings (e.g. credentials, TLS, etc.). Set `server.use_reader_connection_settings` [arg](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters) to `true` in the configuration file to enable this feature, and UI will automatically use the connection settings from the reader configuration when connecting to the data sources. If `pass auth headers` option is enabled in the UI settings, it will take precedence over the reader-wise settings. See [example configuration](https://docs.victoriametrics.com/anomaly-detection/components/server/#example-configuration) for details.


{{< available_from "v1.27.0" anomaly >}} The vmanomaly UI supports proxying authentication headers from [v1.1.0](#v110) and onwards.

This section covers access to the UI and its data sources. For Copilot's connection to a token-protected MCP server, see [MCP authentication](#mcp-authentication).

Consider using [vmauth](https://docs.victoriametrics.com/victoriametrics/vmauth/) in front of both vmanomaly (UI and API) and data sources (VictoriaMetrics / VictoriaLogs) to enforce end-to-end setup for accessing the data from the UI.

> Please refer to [config format](https://docs.victoriametrics.com/victoriametrics/vmauth/#auth-config) of `vmauth` and check [generic proxy example for different backends](https://docs.victoriametrics.com/victoriametrics/vmauth/#generic-http-proxy-for-different-backends)

Use the following example configuration snippet for `vmauth` to proxy auth headers to VictoriaMetrics, VictoriaLogs and vmanomaly instances:

```yaml
users:
  - username: '<username>'
    password: '<password>'
    url_map:
      - src_hosts:
          - "metrics.local.some-domain.net"
        url_prefix: "http://victoriametrics:8428"
      - src_hosts:
          - "vl.local.some-domain.net"
        url_prefix: "http://victorialogs:9428"
      - src_hosts:
          - "vmanomaly.local.some-domain.net"
        url_prefix: "http://vmanomaly:8490"
        keep_original_host: true
```

Then, on [settings panel](#settings-panel) of the UI, set the URLs accordingly, also check the option to forward auth headers to the datasource:

![vmanomaly-ui-sections-settings](vmanomaly-ui-sections-settings.webp)
{class="w-50 mx-auto"}

### Pre-configured Datasource

{{< available_from "v1.28.2" anomaly >}} For a shared deployment with a fixed datasource, set these environment variables at `vmanomaly` startup. The UI then hides its datasource selectors:

- `VMANOMALY_UI_DATASOURCE_URL` - to set static datasource URL
- `VMANOMALY_UI_DATASOURCE_TYPE` - to set datasource type, supported options are `vm` for VictoriaMetrics, `vmlogs` for both VictoriaLogs and VictoriaTraces.

Example usage:
```shell
export VMANOMALY_UI_DATASOURCE_URL=https://play.victoriametrics.com/select/0:0/prometheus
export VMANOMALY_UI_DATASOURCE_TYPE=vm
```

Start `vmanomaly` as usual. All UI queries will use the configured datasource:

![vmanomaly-ui-preconfigured-datasource-1](vmanomaly-ui-preconfigured-datasource-1.webp)

## Preset

Vmanomaly can be deployed in efficient "UI mode" [preset](https://docs.victoriametrics.com/anomaly-detection/presets/#ui), with as simple configuration as:

```yaml
preset: ui
```

This will start vmanomaly instance with a no-operation schedulers, readers, models and the other components, and **will only enable the UI for interactive exploration of anomaly detection models**, so all the resources are dedicated to the UI and no resources are wasted on other components, such as production jobs of anomaly detection (retrieving metrics, running models, writing results, etc.).

The best applications of this mode are:
- Deploy vmanomaly UI as a service to hide the deployment complexity and allow internal users to explore anomaly detection models and their configurations, without the need to run any production jobs of anomaly detection.
- When there is a quick need to explore and validate anomaly detection models and their configurations before deploying them in production jobs, at minimal resource usage.


> However, the UI can be **combined with existing production jobs of anomaly detection, as it is available in non-blocking mode for all running vmanomaly instances** {{< available_from "v1.26.0" anomaly >}}, regardless of the preset or configuration used, just at a cost of increased resource usage.

## Investigate a firing alert

{{< available_from "v1.30.7" anomaly >}} Add an `investigation_url` annotation to a [vmalert rule](https://docs.victoriametrics.com/victoriametrics/vmalert/#alerting-rules) to open the persisted results, configured model and absolute incident window in VMUI. Opening the link does not rerun detection.

This template uses the writer's default [metrics formatting](https://docs.victoriametrics.com/anomaly-detection/components/writer/#metrics-formatting): `__name__: "$VAR"` and `for: "$QUERY_KEY"`. The output label `for` carries the reader query key. The alert rule's `for` field specifies its pending duration. Preserve the query key without a prefix so the link can resolve the configured query.

```yaml
annotations:
  # available from v1.30.7
  investigation_url: 'https://vmanomaly.example.com/api/v1/incident/open?model={{ $labels.model_alias | queryEscape }}&scheduler={{ $labels.scheduler_alias | queryEscape }}&preset={{ $labels.preset | queryEscape }}&query_key={{ index $labels "for" | queryEscape }}&at={{ $activeAt.Unix }}&before=2m&after=30s'
```

Use the public vmanomaly URL, including any `path_prefix`, and preserve the emitted model, scheduler, preset and `for` labels in the alert expression. Optional `label.<name>` parameters select exact source-series labels. Omit alert-only labels. Append `view=inputs` to open the original inputs instead. The link resolves the current configuration on the selected shard and initially supports a shared VictoriaMetrics reader/writer URL and tenant with default metric naming.

> [!WARNING]
> Protect VMUI and both `/api/v1/incident/` endpoints behind the same authenticated gateway. Labels filter results. They do not grant access. If the datasource requires reader credentials, configure [`server.use_reader_connection_settings`](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters) or supported request authentication. Authorized UI users can then query with those reader permissions.

See [vmalert annotation templating](https://docs.victoriametrics.com/victoriametrics/vmalert/#templating) for template syntax. The annotation can coexist with the [vmalert Source link](https://docs.victoriametrics.com/victoriametrics/vmalert/#link-to-alert-source).

<div class="collapse-group mb-3">

{{% collapse name="See an example: investigate a traffic drop" %}}

This example uses a synthetic traffic drop and a real vmalert alerting rule with `anomaly_score > 1` and `for: 1m`. Opening the investigation link reads stored outputs. It does not run anomaly detection.

**1. Open the investigation link from the firing alert.** The orange boxes highlight the annotation and the clickable Source link configured for this dedicated demo.

![A firing traffic-drop alert in vmalert, with its state, investigation annotation and Source link highlighted.](/anomaly-detection/ui-alert-01-firing-alert.webp)
{loading="lazy" decoding="async"}

**2. Inspect the stored outputs and incident window.** VMUI loads `y`, `yhat`, `yhat_lower`, `yhat_upper` and `anomaly_score`. The original input query is available but hidden. This link uses `before=1d&after=10m&step=1m`, showing one day before the alert became active and ten minutes after.

![Light-theme VMUI with the recorded-output query and time range highlighted above aligned traffic, prediction, bounds and anomaly-score series.](/anomaly-detection/ui-alert-02-incident-overview.webp)
{loading="lazy" decoding="async"}

**3. Zoom in on the drop.** The same stored outputs, with the lead-in narrowed to two hours, show traffic falling below the lower bound. The dashed red line marks the synthetic drop's onset, which precedes the alert's active time in this example.

![A closer VMUI chart with a labeled dashed red line at the contextual traffic drop.](/anomaly-detection/ui-alert-03-incident-detail.webp)
{loading="lazy" decoding="async"}

*The traffic, predictions and scores are synthetic. Alert evaluation and UI queries are real. The colored highlights and incident-start line are editorial annotations. Select an image to enlarge it.*

> [!NOTE]
> Annotation values may appear as plain text in the vmalert UI. This dedicated demo configures `-external.url` and `-external.alert.source` so its Source link matches the investigation annotation. That override applies to the entire vmalert instance and also changes the `generatorURL` sent to Alertmanager. Keep the separate annotation and preserve existing production Grafana or VMUI Source destinations unless you deliberately reconfigure them.

{{% /collapse %}}

</div>

## AI Assistance

{{< available_from "v1.29.0" anomaly >}} Copilot is an AI assistant built into the vmanomaly UI. It understands current anomaly detection configuration in the UI and helps iterate faster and obtain better results - without leaving the UI, searching the docs manually, or being an expert in anomaly detection.

### What you can do with Copilot

- **Ask questions** about any model (e.g. [Temporal Envelope](https://docs.victoriametrics.com/anomaly-detection/components/models/#temporal-envelope), [Online Seasonal Quantile](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-seasonal-quantile), or [Online Z-score](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-z-score) - parameters, trade-offs, when to use each)
- **Improve detection quality** - describe what's wrong ("too many false positives", "missing spikes") and Copilot reads the config, searches the docs, and proposes a validated configuration change to fix the issue.
- **Get config suggestions inline** - suggestions appear as interactive cards with an explanation and a YAML diff. Click **Apply** to write the change directly to your current settings, or **Decline** to keep the conversation going.
- {{< available_from "v1.30.0" anomaly >}} **Profile and tune the real query** - with [mcp-vmanomaly](#mcp-tools-server) connected, Copilot can inspect bounded time-series characteristics, recommend an online model, start an asynchronous autotune task, and apply its validated query and model suggestions.
- {{< available_from "v1.32.0" anomaly >}} **Discover available signals** — inspect metric names, labels and bounded series metadata in the selected datasource and tenant before choosing queries. Discovery respects the configured scope and reports truncated results.
- {{< available_from "v1.32.0" anomaly >}} **Build a [dynamic preset](https://docs.victoriametrics.com/anomaly-detection/presets/#dynamic-presets)** — prepare configuration, matching alert rules and optional Compose, Helm or VM Operator files, with resource estimates and explicit draft requirements.

### How it works

Copilot appears as a **chat popup** anchored to the bottom-right corner of the page. The panel is resizable by dragging its left edge, and can be opened or closed by clicking the respective icon.

> [!TIP] Copilot is context-aware
> It reads your active model, scheduler, and anomaly settings from the UI automatically, so you don't need to paste your config manually. {{< available_from "v1.29.2" anomaly >}} It also can read and modify full UI settings, such as data source URL, query parameters, scheduler settings, and more, to provide better suggestions.

Completed tool activity between chat messages is grouped in a collapsible **Tool activity** section. Approvals and generated file cards stay visible. Downloadable YAML has a syntax-highlighted preview. Review draft requirements and validation warnings before using it.

### Configuration

AI Assistant is disabled by default. Enable it with `VMANOMALY_COPILOT_ENABLED=true`, then configure credentials for the selected LLM provider and **explicitly set** `VMANOMALY_COPILOT_MODEL` to the exact model Copilot should use. Do not rely on an implicit default model being selected. Once enabled and configured, Copilot will appear as a chat popup in the bottom-right corner of the UI.


<div class="collapse-group mb-3">

{{% collapse name="Supported providers, model formats and credentials" %}}

Supported providers and model formats:

- **Anthropic** - set `ANTHROPIC_API_KEY`. Model format: `anthropic:<model>`
  - Examples: `claude-haiku-5-5`, `claude-sonnet-5-5`. See [full list](https://platform.claude.com/docs/en/about-claude/models/overview#latest-models-comparison)
- **OpenAI** - set `OPENAI_API_KEY`. Model format: `openai:<model>` or `openai-responses:<model>`
  - Examples: `gpt-6.1-terra`, `gpt-6.2-sol`. See [full list](https://developers.openai.com/api/docs/models)
  - Use `openai-responses:<model>` for models that need the Responses API for tool calls, such as GPT-6.1 Terra. Copilot depends on tool calls
  - {{< available_from "v1.29.1" anomaly >}} OpenAI-compatible non-OpenAI providers are supported through `OPENAI_BASE_URL` + `OPENAI_API_KEY`
  - {{< available_from "v1.29.1" anomaly >}} Azure OpenAI is supported through `AZURE_OPENAI_ENDPOINT` + `OPENAI_API_VERSION` + `AZURE_OPENAI_API_KEY` (or `AZURE_OPENAI_AD_TOKEN`). Do not set both `OPENAI_BASE_URL` and `AZURE_OPENAI_ENDPOINT`
- {{< available_from "v1.29.1" anomaly >}} **Google** - model format: `google-gla:<model>` or `google-vertex:<model>`
  - Use `GOOGLE_API_KEY` for `google-gla`. For `google-vertex`, use Application Default Credentials, a service account (`GOOGLE_APPLICATION_CREDENTIALS`), or `GOOGLE_API_KEY`
  - Example: `google-gla:gemini-4-hydrogen`
- {{< available_from "v1.29.1" anomaly >}} **AWS Bedrock** - use AWS credentials or an IAM role. Model format: `bedrock:<model>`
  - Preferred: set `AWS_BEARER_TOKEN_BEDROCK` and `AWS_DEFAULT_REGION`
  - Alternative: set `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and `AWS_DEFAULT_REGION` (add `AWS_SESSION_TOKEN` if using a session token)
  - Example: `bedrock:global.anthropic.claude-sonnet-5-5`. Newer Claude models on Bedrock are served through cross-Region inference profiles, so use a profile ID with a `global.`, `us.` or `eu.` prefix
- {{< available_from "v1.29.1" anomaly >}} **OpenRouter** - set `OPENROUTER_API_KEY`. Model format: `openrouter:<model>`
  - Example: `openrouter:anthropic/claude-sonnet-5.5`

Set the credentials matching your selected provider:

```bash
# Anthropic
export ANTHROPIC_API_KEY=your_key_here

# OpenAI
export OPENAI_API_KEY=your_key_here

# OpenAI-compatible non-OpenAI providers
export OPENAI_BASE_URL=https://api.example.com/v1
export OPENAI_API_KEY=your_key_here

# Azure OpenAI
export AZURE_OPENAI_ENDPOINT=https://example.openai.azure.com
export OPENAI_API_VERSION=2024-10-21
export AZURE_OPENAI_API_KEY=your_key_here
# or: export AZURE_OPENAI_AD_TOKEN=your_entra_token

# Google Generative Language API
export GOOGLE_API_KEY=your_key_here

# Google Vertex AI service account
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/service-account.json
# or use Application Default Credentials: gcloud auth application-default login

# OpenRouter
export OPENROUTER_API_KEY=your_key_here

# AWS Bedrock (preferred: bearer token)
export AWS_BEARER_TOKEN_BEDROCK=your_bearer_token
export AWS_DEFAULT_REGION=us-east-1
# AWS Bedrock (alternative: access key pair or IAM role)
# export AWS_ACCESS_KEY_ID=your_access_key
# export AWS_SECRET_ACCESS_KEY=your_secret_key
# export AWS_DEFAULT_REGION=us-east-1
# export AWS_SESSION_TOKEN=your_session_token  # if using a session token
```

{{% /collapse %}}

</div>

Explicitly set the model Copilot should use:

```bash
export VMANOMALY_COPILOT_MODEL=openai-responses:gpt-6.1-terra  # or openai-responses:gpt-6-luna for cost-sensitive, high-volume use
```

### Copilot usage and estimated cost

{{< available_from "v1.30.5" anomaly >}} To confirm that Copilot initialized for a particular instance, check `vmanomaly_copilot_enabled{instance="<scrape-target>"}` on its QueryServer metrics: `1` means available, `0` means disabled or unavailable at startup. Missing data does not mean disabled. Check the scrape target’s `up` metric. Use `vmanomaly_copilot_configured` alongside it: `configured=0, enabled=0` means intentionally disabled. `configured=1, enabled=0` means requested but unavailable. This startup status does not test live provider credentials, quota, or MCP connectivity. See [AI Copilot metrics](https://docs.victoriametrics.com/anomaly-detection/components/monitoring/#ai-copilot-metrics).

{{< available_from "v1.30.5" anomaly >}} UI v1.9.0 shows token usage and approximate USD costs for individual responses and the current conversation. Expand a usage row to see model request and response counts, cached input tokens, and the provider/model used. See an example below (illustrative values).

<div class="collapse-group mb-3">

{{% collapse name="Example usage details" %}}

```text
Conversation: 23,984 input · 863 output tokens · ≈ $0.056598
2 model requests · 2 reported responses.
Cached input: 0 read, 0 written (included in input).
anthropic:claude-sonnet-5-5
Estimate uses model list prices; actual billing may differ. Excludes tool/server compute costs.
Total covers this chat since it was opened or cleared.
```

{{% /collapse %}}

</div>

Estimates use model list prices and provider-reported usage. Consult provider billing for actual charges and configure spending limits separately. Unknown prices display **Cost unavailable**, and incomplete accounting or a mix of priced and unpriced responses produces a partial estimate. Totals cover usage received by this browser chat and reset when the page is reloaded or the conversation is cleared. Closing and reopening the chat panel does not reset them. No extra provider requests are made to calculate costs.

See [AI Copilot metrics](https://docs.victoriametrics.com/anomaly-detection/components/monitoring/#ai-copilot-metrics) for process-wide estimated-cost and pricing-availability counters.

### Copilot context budgets

{{< available_from "v1.30.5" anomaly >}} Configure the backend with `VMANOMALY_COPILOT_MAX_CONTEXT_BYTES` (default `320000`) and `VMANOMALY_COPILOT_MAX_OUTPUT_TOKENS` (default `8192`). The backend compacts duplicate completed tool results while preserving query and approval data. Oversized requests can still be refused locally. Start a fresh conversation or narrow the request. These byte and output-token ceilings are independent and do not guarantee that every provider request fits its context window.

See [AI Copilot metrics](https://docs.victoriametrics.com/anomaly-detection/components/monitoring/#ai-copilot-metrics) to inspect context growth, provider-reported usage and budget refusals.

{{< available_from "v1.32.0" anomaly >}} Preset analysis also has per-request tool budgets, including failed attempts. When analysis cannot finish, Copilot can return drafts with quality marked unverified. Context-budget failures are not automatically retried. Start a new conversation when requested.

### MCP tools server

Connects Copilot to [mcp-vmanomaly](https://github.com/VictoriaMetrics/mcp-vmanomaly) for full tool access (built-in docs, models configuration and validation, alerts recommendation, service healthchecks, etc.). Full [tools list](https://github.com/VictoriaMetrics/mcp-vmanomaly?tab=readme-ov-file#toolset):

> [!NOTE]
> Only `http` [mode](https://github.com/VictoriaMetrics/mcp-vmanomaly?tab=readme-ov-file#modes) is supported. Set `VMANOMALY_MCP_SERVER_URL` to the MCP server HTTP endpoint. The server must be reachable from within the vmanomaly container.

Copilot calls MCP from the vmanomaly backend. MCP can call back into the vmanomaly API. These are separate connections, with separate endpoint and TLS settings:

```mermaid
---
config:
  flowchart:
    nodeSpacing: 35
    rankSpacing: 55
    padding: 8
---
flowchart TD
    browser["Browser / VMUI"] --> backend["vmanomaly backend<br/>Copilot and API"]
    backend -->|Model requests| provider["Configured model provider"]
    backend -->|MCP tools| mcp["mcp-vmanomaly"]
    mcp -->|API calls| backend
```

The **MCP tools** connection uses `VMANOMALY_MCP_SERVER_URL` in the vmanomaly process. The return **API calls** use `VMANOMALY_ENDPOINT` in the MCP process. Each address must be reachable from the process making the request. The model-provider connection is independent of both.

For example:

```bash
export VMANOMALY_MCP_SERVER_URL=http://localhost:8081/mcp
```

For HTTPS access to VMUI/API and MCP client certificates, see [TLS and mutual TLS](https://docs.victoriametrics.com/anomaly-detection/components/server/#tls-and-mutual-tls). The MCP-to-vmanomaly connection is configured separately from `VMANOMALY_MCP_SERVER_URL`.

> [!TIP]
> Use `localhost` only when the vmanomaly process can reach the MCP server on its own loopback interface (for example, both running on the host). If vmanomaly runs in a separate Docker container, use a reachable container or host address instead.

<div class="collapse-group mb-3">

{{% collapse name="Docker example: run mcp-vmanomaly and vmanomaly in one network" %}}

Run `mcp-vmanomaly` and vmanomaly UI in the same Docker network so they can reach each other by container name:

```bash
docker network create vmanomaly-network

docker run -d --rm \
  --name mcp-vmanomaly \
  --network vmanomaly-network \
  -e VMANOMALY_ENDPOINT=http://vmanomaly-instance:8490 \
  -e MCP_SERVER_MODE=http \
  -e MCP_LISTEN_ADDR=:8081 \
  ghcr.io/victoriametrics/mcp-vmanomaly

docker run -it --rm \
  --name vmanomaly-instance \
  --network vmanomaly-network \
  -e VMANOMALY_COPILOT_ENABLED=true \
  -e OPENAI_API_KEY \
  -e VMANOMALY_COPILOT_MODEL=openai-responses:gpt-6.1-terra \
  -e VMANOMALY_MCP_SERVER_URL=http://mcp-vmanomaly:8081/mcp \
  -p 8080:8080 \
  -p 8490:8490 \
  victoriametrics/vmanomaly:v1.34.1 \
  vmanomaly_config.yaml -eula
```

{{% /collapse %}}

</div>

#### MCP authentication

{{< available_from "v1.33.2" anomaly >}} If mcp-vmanomaly requires a token (`MCP_AUTH_TOKEN` or `MCP_AUTH_TOKEN_FILE`, [v0.7.0](https://github.com/VictoriaMetrics/mcp-vmanomaly/releases/tag/v0.7.0) or later), give Copilot the same token with **one** of these settings:

- `VMANOMALY_MCP_AUTH_TOKEN`: the token itself, without the `Bearer ` prefix.
- `VMANOMALY_MCP_AUTH_TOKEN_FILE`: path to a file that holds the token, for example a mounted Kubernetes Secret.

Copilot sends the token as `Authorization: Bearer <token>` with every MCP request. `VMANOMALY_MCP_HEADERS` adds other request headers as comma-separated `Name=value` pairs, for example routing headers for a proxy in front of the MCP server. It cannot set `Authorization` when a token is set.

> [!NOTE]
> These settings are read at startup, so restart vmanomaly after rotating the token, as for the MCP server itself.

If Copilot cannot use the MCP server:

| Situation | What happens | What to check |
| --- | --- | --- |
| Invalid settings: both token variables, an empty or unreadable token file, or malformed headers | Copilot is unavailable: its health endpoint (`/copilot/health`) reports `miss-configured` with the reason, and the `vmanomaly_copilot_enabled` [metric](https://docs.victoriametrics.com/anomaly-detection/components/monitoring/#ai-copilot-metrics) is `0` | The reason in `/copilot/health` |
| The MCP server rejects the token (HTTP `401`) | Chats continue without MCP tools. vmanomaly logs an error that names the token settings, and Copilot tells the user that the tools are unavailable | The token matches the server's `MCP_AUTH_TOKEN` |
| HTTP `403` | Chats continue without MCP tools, and vmanomaly logs a warning with the status | mcp-vmanomaly returns `403` from its Host check when a proxy on the same host forwards requests over loopback with a different `Host` header (see `MCP_DISABLE_LOCALHOST_PROTECTION` in the [MCP configuration](https://github.com/VictoriaMetrics/mcp-vmanomaly#configuration)). A proxy in front of the server can also return it |

> [!NOTE]
> A `user:password@` login in `VMANOMALY_MCP_SERVER_URL` is sent as Basic auth only when neither a token nor an `Authorization` header is set. mcp-vmanomaly itself accepts only Bearer tokens, so use a login only for a proxy in front of it.

<div class="collapse-group mb-3">

{{% collapse name="Docker example with a token" %}}

The Docker setup above, with a token. The variables are passed by name (`-e NAME` without a value), so Docker reads them from the environment and the token does not appear in the command line:

```bash
export MCP_AUTH_TOKEN="$(cat /path/to/mcp-token)"
export VMANOMALY_MCP_AUTH_TOKEN="$MCP_AUTH_TOKEN"

docker run -d --rm \
  --name mcp-vmanomaly \
  --network vmanomaly-network \
  -e VMANOMALY_ENDPOINT=http://vmanomaly-instance:8490 \
  -e MCP_SERVER_MODE=http \
  -e MCP_LISTEN_ADDR=:8081 \
  -e MCP_AUTH_TOKEN \
  ghcr.io/victoriametrics/mcp-vmanomaly

docker run -it --rm \
  --name vmanomaly-instance \
  --network vmanomaly-network \
  -e VMANOMALY_COPILOT_ENABLED=true \
  -e OPENAI_API_KEY \
  -e VMANOMALY_COPILOT_MODEL=openai-responses:gpt-6.1-terra \
  -e VMANOMALY_MCP_SERVER_URL=http://mcp-vmanomaly:8081/mcp \
  -e VMANOMALY_MCP_AUTH_TOKEN \
  -p 8080:8080 \
  -p 8490:8490 \
  victoriametrics/vmanomaly:v1.34.1 \
  vmanomaly_config.yaml -eula
```

Container environment variables remain visible to anyone who can run `docker inspect`. To avoid that, mount the token as a file and set `VMANOMALY_MCP_AUTH_TOKEN_FILE` (and `MCP_AUTH_TOKEN_FILE` for the MCP server) instead.

{{% /collapse %}}

{{% collapse name="Kubernetes example (Helm chart)" %}}

In Kubernetes, read the token from the same Secret that the MCP server uses. For example, with the [vmanomaly Helm chart](https://docs.victoriametrics.com/helm/victoria-metrics-anomaly/):

```yaml
env:
  - name: VMANOMALY_MCP_SERVER_URL
    value: http://<mcp-service>.<namespace>.svc:8081/mcp
  - name: VMANOMALY_MCP_AUTH_TOKEN
    valueFrom:
      secretKeyRef:
        name: <mcp-token-secret>
        key: <key>
```

{{% /collapse %}}

</div>

> [!NOTE]
> Copilot in vmanomaly v1.33.1 and earlier cannot send a token. With those versions, either run an MCP instance without `MCP_AUTH_TOKEN` that only vmanomaly pods can reach (for example, restricted by a NetworkPolicy), or add the header with a proxy, such as [vmauth](https://docs.victoriametrics.com/victoriametrics/vmauth/) listening on `127.0.0.1` in the vmanomaly pod with `unauthorized_user.headers: ["Authorization: Bearer %{MCP_AUTH_TOKEN}"]`, and point `VMANOMALY_MCP_SERVER_URL` at that proxy.


## Guided tours

Use **Take a tour** in the header to explore the UI with built-in demo data, without connecting a datasource. Follow the tours in workflow order:

- {{< available_from "v1.32.0" anomaly >}} **Get started** — Add queries, configure a model and run anomaly detection.
- {{< available_from "v1.32.0" anomaly >}} **Tune a model with marks** — Mark what’s anomalous to guide model tuning toward the patterns and deviations that matter to you.
- {{< available_from "v1.33.0" anomaly >}} **Work with results** — Review the last-run summary, export configuration and explore example alert rules.
- {{< available_from "v1.33.0" anomaly >}} **Share results** — Share links and download results with privacy options.

> [!NOTE]
> Tours start only when selected and restore your previous workspace when they end. Use demo data to explore the UI. Connect your own datasource for production.

## UI Navigation

The UI has four main areas:

- [**Query Explorer**](#query-explorer): A vmui-like interface for typing and executing MetricsQL/LogsQL queries to visualize data.
- [**Model Panel**](#model-panel): A form for editing anomaly detection model hyperparameters and applying domain knowledge settings.
- [**Visualization Panel**](#visualization-panel): A space for visualizing model performance and anomalies.
- [**Settings Panel**](#settings-panel): A section for configuring global settings and preferences for the vmanomaly UI, including data source configuration.

### Query Explorer

{{< available_from "v1.30.5" anomaly >}} UI v1.9.0 supports multiple named queries in one experiment. Add, remove, rename, reorder or disable query rows, and select which active aliases a model uses. Saved query sets and URL sharing retain query composition and business policies.

For each query, optionally configure [`data_range`](https://docs.victoriametrics.com/anomaly-detection/components/reader/#per-query-parameters), [`detection_direction`](https://docs.victoriametrics.com/anomaly-detection/components/models/#detection-direction), [`min_dev_from_expected`](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-deviation-from-expected) and [`min_rel_dev_from_expected`](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-relative-deviation-from-expected). **Use model default** means the field inherits its model fallback. Turn it off to apply a **Query override**. Explicit zero deviations, `both`, and unbounded ranges are valid overrides. Editing a query override does not change the model defaults. Relative deviations are calculated as a percentage of the expected value.

Use Query Explorer to run MetricsQL or LogsQL queries and visualize input data.

![Query Explorer with two named queries, per-query business policies and model-default inheritance controls](vmanomaly-ui-sections-explore.webp)

Users can:
- Enter, autocomplete, prettify and execute queries to retrieve and plot the data from the configured data source (see [settings panel](#settings-panel) for data source configuration).
- Adjust the (inference) time range and resolution (step) for data visualization and anomaly detection purposes.
- Access query history and saved queries for quick access to frequently used queries.
- Switch tenants (if data source supports multi-tenancy) and access [settings panel](#settings-panel) for global UI configuration.

Open **Queries** to browse the **Session**, **History**, **Favorites** and **Server** tabs. In **Session**, **History** and **Favorites**, search for a query set and expand **Show query details** to inspect its named expressions and business policies before reusing it.

{{< available_from "v1.30.6" anomaly >}} UI v1.9.1 presents **Server** queries as a flat list. Use search and the model filter together. A query may belong to several models, shown as badges. Each row supports append or replace, with or without running, plus copy and favorite actions. Selecting queries opens a bulk-action bar showing selected aliases and indicating selections hidden by the current filter. Bulk actions apply to the entire selection. See the UI's keyboard-shortcuts help for Queries-sheet shortcuts.

![Queries menu showing history entries with named queries and expanded business policies](vmanomaly-ui-queries-menu.webp)

[Back to UI navigation](#ui-navigation)

### Visualization Panel

The Visualization Panel displays either raw query results or model output, depending on the selected action.

After selecting **Execute Query**:

![vmanomaly-ui-sections-plot-area-query-mode](vmanomaly-ui-sections-plot-area-query-mode.webp)

All returned series appear in one vmui-like plot with zooming and panning.

After selecting **Detect Anomalies**:

![vmanomaly-ui-sections-plot-area-detect-mode](vmanomaly-ui-sections-plot-area-detect-mode.webp)

The plot groups model output by input series and compares actual values (`y`) with predictions (`yhat`), confidence intervals (`yhat_lower`, `yhat_upper`), and detected anomalies. Hover over an anomaly marker to inspect its score and labels.

Toggle individual output series from the legend.

{{< available_from "v1.33.0" anomaly >}} Configured **Business Boundaries** appear automatically, showing [detection direction](https://docs.victoriametrics.com/anomaly-detection/components/models/#detection-direction) and combined [absolute](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-deviation-from-expected) and [relative](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-relative-deviation-from-expected) minimum-deviation bands. Use legend controls in single-series charts. For multivariate results, expand a signal to see its bounds. Earlier UI versions require enabling **Business Boundaries** manually.

[Back to UI navigation](#ui-navigation)

### Model Panel

![vmanomaly-ui-sections-model](vmanomaly-ui-sections-model.webp)

The Model Panel provides:

- Scheduling controls such as **Fit Every**, **Fit Window**, and {{< available_from "v1.28.0" anomaly >}} **Infer Every** for imitating [production scheduling](https://docs.victoriametrics.com/anomaly-detection/components/scheduler/#periodic-scheduler).
- An override for the default [anomaly detection threshold](https://docs.victoriametrics.com/anomaly-detection/faq/#what-is-anomaly-score) of `1.0`.
- Actions for running or canceling detection, downloading results, and exporting model configurations or example alerting rules.

> {{< available_from "v1.28.0" anomaly >}} For [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models), combine **Exact** mode with **Infer Every** to reproduce causal production micro-batches. This gives a more representative backtest at the cost of additional computation.

A form-based menu configures model hyperparameters and domain knowledge:

- Model selection, for example Temporal Envelope or Online MAD.
![vmanomaly-ui-model-config-menu](vmanomaly-ui-model-config-menu.webp)
- A wizard with **model-agnostic settings** such as detection direction, data range, clipping, and minimum deviation, plus the selected model's hyperparameters. {{< available_from "v1.27.0" anomaly >}} Press **Tab** to autocomplete suggested values.
  <a class="content-image d-flex justify-content-center" data-bs-target="#image-modal" data-bs-toggle="modal" href="/anomaly-detection/vmanomaly-ui-model-config-wizard.webp"><img alt="vmanomaly-ui-model-config-wizard" class="w-75 mx-auto" src="/anomaly-detection/vmanomaly-ui-model-config-wizard.webp" style="min-width: 0;" /></a>

[Back to UI navigation](#ui-navigation)

### Settings Panel

The vmui-like "Settings" panel allows users to configure global settings and preferences for the vmanomaly UI, including:

- Server URL (vmanomaly)
- Datasource URL (VictoriaMetrics, VictoriaLogs)
- Timezone
- UI Theme
- {{< available_from "v1.27.0" anomaly >}} Auth Headers forwarding to datasource (VictoriaMetrics, VictoriaLogs).

![vmanomaly-ui-sections-settings](vmanomaly-ui-sections-settings.webp)
{class="w-50 mx-auto"}

[Back to navigation](#ui-navigation)

## Multivariate Investigation

{{< available_from "v1.30.5" anomaly >}} UI v1.9.0 can investigate supported multivariate models using multiple aligned signals. Choose a multivariate class exposed by the connected server, select the query aliases it should use, and configure `groupby` with the labels identifying independent entities. For example, grouping by `service` creates a separate joint model for each service label value. Signals from different services are not mixed. One query can return several channels, and several named queries can contribute channels to the same group.

> [!WARNING]
> The multivariate UI is experimental. Its layout and interactions may change. Validate results against representative history before using the configuration in production. Availability depends on the connected server's model catalog. This does not imply support for every model topology or custom model.

The workspace lets you select an anomaly-ranked group, compare normalized input signals, inspect its joint anomaly score and anomaly regions, and focus or pin individual channels with forecast and interval diagnostics. A joint anomaly score describes the group. Per-channel plots help investigate contributing behavior and do not turn the result into independent univariate detections. Empty or misaligned inputs require correcting the queries, grouping labels or time range.

1. Execute the intended queries and check that each required group has matching input channels.
2. Select a supported multivariate model and set `groupby` to the entity labels. Keep query-specific policies on their query rows.
3. Detect anomalies, choose a group, and inspect the joint score alongside its channels. Consecutive-point filtering controls which anomalous streaks are displayed. It is separate from model fitting and production alert persistence.
4. Review the resulting configuration before exporting it. Additional channel diagnostics can increase output cardinality. UI experiments do not change production writer settings automatically.

![Multivariate investigation with normalized input signals, a joint anomaly score and expanded per-channel forecast diagnostics](vmanomaly-ui-multivariate-investigation.webp)

### Multivariate suggestions and autotune

With [mcp-vmanomaly](https://github.com/VictoriaMetrics/mcp-vmanomaly/releases) **v0.4.0 or later**, **vmanomaly v1.30.5 or later** and **UI v1.9.0 or later**, Copilot can propose named queries and their policies, then tune the actual multivariate class with all active inputs in one shared study. Grouping and per-query policies are preserved. Each candidate is evaluated across the aligned groups, and the returned model configuration is shared across them. Tune the multivariate configuration jointly to evaluate relationships between channels.

Review and approve suggestions before applying them. If the queries changed while a suggestion was pending, request a refreshed suggestion. Upgrade the MCP server to v0.4.0 or later to use this workflow. Updating the UI alone does not upgrade its tools.

For online-model experiments intended to run without refits, use `exact: true`, match `infer_every` to the query step, and choose `fit_every` longer than the displayed inference range. For example, a 30-day range can use `fit_every: 35d`. `fit_window` independently provides initialization history. Exact inference alone does not disable refits. Choose production refit cadence separately according to drift and operational needs.

## Configuration Sharing

Based on the needs, either 
- Full UI state can be [shared via URL](#url-sharing)
- Or model part / full service configuration can be [viewed and exported in production-ready YAML format](#yaml-configuration).

[Default state](#default-state) can simplify both sharing and experimentation by preconfiguring the UI state on vmanomaly startup.

### URL Sharing

> [!TIP]
> From VMUI v1.12.0 (vmanomaly v1.33.0), use the header **Copy link** button to copy a URL for the current view.

Similarly to vmui, vmanomaly UI supports **configuration sharing via URL** by encoding the UI state in the URL. This allows users to share their UI state (including queries, time ranges, model type and hyperparameters, and other settings) by copying and sharing the URL from the browser's address bar.

Once the desired UI state is set up (query, time range, model configuration, etc.), the URL can be copied from the browser's address bar and shared with others, who can then open the URL in their browsers to see the same UI state (given that the data source is accessible to them).

![vmanomaly-ui-state-sharing-url](vmanomaly-ui-state-sharing-url.webp)

<p></p>
<p>Example URL content:</p>

```shellhelp
http://localhost:8490/vmui/#/?anomaly_threshold=1.0&fit_window=1d&fit_every=7d&g0.range_input=7d&g0.end_input=2025-09-30T16%3A56%3A13&g0.relative_time=last_7_days&g0.tab=0&g0.tenantID=0&datasourceUrl=https%3A%2F%2Fplay.victoriametrics.com%2Fselect%2F0%2Fprometheus&g0.expr=sum%28rate%28node_cpu_seconds_total%7Bmode%3D%7E%22%28softirq%7Cuser%7Ciowait%29%22%7D%5B10m%5D%29%29+by+%28container%2C+mode%29&g0.step_input=30m&model_config=%257B%2522modelType%2522%253A%2522rolling_quantile%2522%252C%2522settings%2522%253A%257B%2522detection_direction%2522%253A%2522above_expected%2522%252C%2522data_range%2522%253A%255B0%252C100%255D%252C%2522scale%2522%253A%255B1%252C1%255D%252C%2522clip_predictions%2522%253Atrue%252C%2522min_dev_from_expected%2522%253A%255B0%252C6%255D%252C%2522anomaly_score_outside_data_range%2522%253A1.01%252C%2522quantile%2522%253A0.9%252C%2522window_steps%2522%253A48%257D%252C%2522modelSpec%2522%253A%257B%2522class_name%2522%253A%2522rolling_quantile%2522%252C%2522class%2522%253A%2522model.rolling_quantile.RollingQuantileModel%2522%252C%2522detection_direction%2522%253A%2522above_expected%2522%252C%2522data_range%2522%253A%255B0%252C100%255D%252C%2522scale%2522%253A%255B1%252C1%255D%252C%2522clip_predictions%2522%253Atrue%252C%2522min_dev_from_expected%2522%253A%255B0%252C6%255D%252C%2522anomaly_score_outside_data_range%2522%253A1.01%252C%2522window_steps%2522%253A48%252C%2522quantile%2522%253A0.9%257D%252C%2522isValidated%2522%253Atrue%257D
```

### Default State

{{< available_from "v1.28.5" anomaly >}} It is possible to preconfigure the default UI state via url-encoded `ui_default_state` parameter, so that `/vmui/` opens with the intended model settings, time range, query and other parameters, which improves user experience by allowing direct access to specific views without manual configuration each time, including state sharing or faster experimentation for internal teams.

This parameter can be set in `server` [section](https://docs.victoriametrics.com/anomaly-detection/components/server/) of the [configuration file](https://docs.victoriametrics.com/anomaly-detection/components/) using the `ui_default_state` parameter. 

> Default state is static by nature, so changing it requires either vmanomaly service restart or enabling [hot-reload mode](https://docs.victoriametrics.com/anomaly-detection/components/#hot-reload) via `--watch` flag.

Example usage (based on [UI preset](#preset) mode):

```yaml
preset: ui
# other sections, if needed e.g. settings

server:
  ui_default_state: '#/?anomaly_threshold=1.0&anomaly_consecutive=true&fit_window=3d'
  # other server parameters, if needed e.g. port, max_concurrent_tasks, etc.
```

After that, accessing `http://<vmanomaly-host>:<port>/vmui/` (e.g. `http://localhost:8490/vmui/`) will open the UI with the preconfigured default state: `anomaly_threshold=1.0`, consecutive anomaly mode turned on and `fit_window=3d` given the example above.

> Please refer to [URL sharing](#url-sharing) section for details on how to construct and copy the desired UI state URL.

### YAML Configuration

{{< available_from "v1.33.0" anomaly >}} After choosing a model and validating its settings, open **More → Export config (YAML)**. Turn **Model only** on to export the `models` section for an existing configuration, or off for a complete configuration. Select **Copy** or **Download** to save the YAML.

## Optimize Resource Usage

Based on expected usage patterns (quick experiments, internal team serving, number of users, etc.) it is recommended to tune resource usage by adjusting the following parameters in the `server` [section](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters) and `settings` [section](https://docs.victoriametrics.com/anomaly-detection/components/settings/) of the configuration file:

```yaml
server:
  # Port for the UI server (default: 8490)
  port: 8490
  # Limit on concurrent tasks to manage UI load (default: 2) 
  max_concurrent_tasks: 2

settings:
  # Number of workers for single job speed-ups (default: 1)
  n_workers: 2
  # Adjust logging levels to reduce verbosity  
  logger_levels: 
    vmanomaly: WARNING
    reader: INFO
    model: INFO
    # ...
```

`max_concurrent_tasks` limits the number of concurrent tasks (e.g. running anomaly detection on queried data) to avoid overloading the UI when multiple users are using it simultaneously, and `n_workers` [option](https://docs.victoriametrics.com/anomaly-detection/components/settings/#parallelization) controls the number of workers for parallel processing of single tasks (e.g. running anomaly detection on queried data faster).

Please note that numbers <= 0 for `n_workers` mean number of available CPU cores, and these workers would be shared with other components of vmanomaly, such as production jobs of anomaly detection (retrieving metrics, running models, writing results, etc.), if they are enabled.

### Preset Usage

If using the `ui` preset, just specify:

```yaml
preset: ui

server:
  # Port for the UI server (default: 8490)
  port: 8490
  # Limit on concurrent tasks to manage UI load (default: 2)
  max_concurrent_tasks: 5
  # path_prefix: /my-app  # optional, available from v1.28.4
  # To locate the UI at http://<vmanomaly-host>:8490/my-app/vmui/

settings:
  # Number of workers for single job speed-ups (default: 1)
  n_workers: 2
  # Adjust logging levels to reduce verbosity
  logger_levels:
    vmanomaly: WARNING
    # ...
```

in instance configuration file, it will be recursively merged with preset pre-filled configuration to produce the final configuration.

### Mixed Usage

If mixing the UI alongside production jobs of anomaly detection is expected, it is recommended to adjust the parameters to optimize resource usage, as well as configuring the `reader` and `writer` components appropriately for the production jobs.

```yaml

settings:
  # Number of workers for mixed usage (numbers <= 0 mean number of available CPU cores)
  n_workers: -1        
  # Adjust logging levels to reduce verbosity
  logger_levels:
    vmanomaly: WARNING
    reader: INFO
    model: INFO
    writer: INFO
    # ...

server:
  # Port for the UI server (default: 8490)
  port: 8490
  # Limit on concurrent tasks to manage UI load (default: 2)
  max_concurrent_tasks: 5
  # override server's configured URL path prefix for all HTTP routes
  # e.g. locate the UI at http://<vmanomaly-host>:8490/my-app/vmui/
  # available from v1.28.4
  # path_prefix: /my-app

# other production components, e.g. schedulers, models, reader, writer, etc.
```

## Example Usage

Run vmanomaly in `ui` preset mode (experimenting) with a configuration file `config.yaml` (see [preset usage](#preset-usage) section for details):

```yaml
preset: ui

# other optional server/settings parameters, e.g. port, max_concurrent_tasks, n_workers, logger_levels, etc.
```

using one of the [deployment methods](https://docs.victoriametrics.com/anomaly-detection/quickstart/#how-to-install-and-run-vmanomaly) in a [QuickStart guide](https://docs.victoriametrics.com/anomaly-detection/quickstart/), e.g. via Docker.

Retrieve the UI at `http://<vmanomaly-host>:<port>` (e.g. at `http://localhost:8490` if running locally with default port) and start exploring anomaly detection models and their configurations interactively.

### Explore Input Data

Start by entering valid MetricsQL/LogsQL queries in the Query Explorer to visualize the data from the configured data source (see [settings panel](#settings-panel) for data source configuration) - that's the data on which anomaly detection models will be applied.

Set appropriate tenants (if data source supports multi-tenancy) and access [settings panel](#settings-panel) for global UI configuration, if needed.

Set up the time range and resolution (step) for data visualization and anomaly detection purposes - e.g. last 7 days with 30m step, especially if the data has daily/weekly seasonality. Also, set the step according to the desired granularity of anomaly detection results (e.g. 30m step for 30m granularity) which itself is based on alerting needs and latency requirements.

![Query Explorer with two named queries, per-query business policies and model-default inheritance controls](vmanomaly-ui-sections-explore.webp)

Pay attention to trends, seasonality, noise, outliers, and other patterns in the data, which can influence the choice of anomaly detection model and its hyperparameters. Use [Temporal Envelope](https://docs.victoriametrics.com/anomaly-detection/components/models/#temporal-envelope) for complex data with trend or calendar patterns, and [Online MAD](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-mad) for simple, mostly stationary data where robustness to outliers matters.

![vmanomaly-ui-sections-plot-area-query-mode](vmanomaly-ui-sections-plot-area-query-mode.webp)


### Select and Configure Model

Choose an appropriate anomaly detection model from the Model Panel based on the characteristics of the data and the specific requirements (domain knowledge) of the use case.

![vmanomaly-ui-sections-model](vmanomaly-ui-sections-model.webp)

Set the "Fit Every" and "Fit Window" parameters to control how often and over what time window the model is retrained on new data to imitate production behavior - e.g. fit every 7 days on a rolling window of last 14 days.

{{< available_from "v1.28.0" anomaly >}} Set the "Infer Every" and toggle "Exact" mode parameters for [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) to imitate production inference behavior - e.g. infer every = 1h with step = 1m will result in exact mode for hourly micro-batches of up to 60 1m datapoints.

Tune the model hyperparameters and apply domain knowledge settings using the form-based menu in the Model Panel. See (i) tooltips for parameter descriptions and [model documentation](https://docs.victoriametrics.com/anomaly-detection/components/models/) link for recommended values and guidelines.

To try suggested parameter settings, use [Tune a model](#tune-a-model), then review the results before applying them.

![vmanomaly-ui-model-config-wizard](vmanomaly-ui-model-config-wizard.webp)
{class="w-75 mx-auto"}

For example, for a **MAD online** [model](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-mad), that should be run on a query, returning per-mode CPU utilization (as fractions of 1, data range `[0, 1]`), where you are interested in capturing **spikes of at least 6% deviations** from expected behavior:

Set the **model-agnostic** parameters to encode the domain knowledge:
- [detection direction](https://docs.victoriametrics.com/anomaly-detection/components/models/#detection-direction) to `above expected` for capturing high anomalies (spikes)
- data range to `[0, 1]` for CPU utilization fractions and proper prediction clipping
- [minimum deviation from expected](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-deviation-from-expected) to `[0, 0.06]` for capturing spikes of at least 6% deviations in magnitude
- (optionally) [anomaly score outside data range](https://docs.victoriametrics.com/anomaly-detection/components/models/#score-outside-data-range) to `5.0` for automatically marking values outside data range as anomalies (e.g. to catch improper query returning CPU > 100% or < 0%)
- [clip predictions](https://docs.victoriametrics.com/anomaly-detection/components/models/#clip-predictions) to `true` for avoiding nonsensical predictions outside data range
- [scale](https://docs.victoriametrics.com/anomaly-detection/components/models/#scale) to `[1, 1]` unless you will see improper width of confidence intervals from the experiments (e.g. too wide/narrow) given the model-specific hyperparameters and false positives/negatives observed in the results.

Set the **model-specific** hyperparameters:
- `threshold` to `3` for capturing significant deviations
- `decay` to `0.995` for adapting to changing data patterns reasonably fast.

Check the parameters for validity and consistency by hitting the "Validate" button, which will also provide warnings if some parameters are inconsistent (e.g. decay is set outside of `[0, 1]` range or `threshold` is set to a negative value), then hit "Save" to apply the changes.

### Detect Anomalies

Hit the "Detect Anomalies" button to run anomaly detection on the queried data with the selected model and its configuration.

> The long running task (e.g. detection on misconfigured query returning too much metrics) can be canceled by hitting the "Cancel" button.

![vmanomaly-ui-sections-plot-area-detect-mode](vmanomaly-ui-sections-plot-area-detect-mode.webp)

Iterate over the legend to view **individual vmanomaly output** (e.g. actual values, expected values, confidence intervals, anomalies, etc.) for different series returned by the query.

Iterate over **returned timeseries by query** to see how the model performed on different series, and whether the detected anomalies make sense in the context of the data and the use case (their % of total points, magnitude, duration, etc.).

> {{< available_from "v1.28.2" anomaly >}} Starting from [v1.4.0](#v140) The timeseries are now sortable in the legend by clicking on the respective column headers (both label- and statistics-based columns are supported, e.g., sort by series name, anomaly count). Press "Table View" toggle to use this feature.

Until satisfied with the results, finetune the model hyperparameters and domain knowledge settings in the Model Panel (or change the model type), and rerun anomaly detection on the queried data.

Once satisfied with the results, do the following.

>  Many tabs can be opened in parallel in the browser, so multiple experiments can be run in parallel, and the results can be compared by switching between tabs. Local settings (e.g. queries, time ranges, model configurations, etc.) are preserved in each tab, so different experiments do not interfere with each other.

### Work with Results

If the **results** do not look good, the model hyperparameters and domain knowledge settings can be further finetuned in the Model Panel, and anomaly detection can be [rerun on the queried](#detect-anomalies) data until satisfactory results are achieved.

If the **results** look good, but should be shared with others first, {{< available_from "v1.32.0" anomaly >}} use **More → Download results** to export query or anomaly results as JSON. Choose the current range and, when needed, privacy replacements that stay consistent within the loaded results. See also [configuration sharing](#configuration-sharing) section for details.

If the results look good, export a production configuration through **More → Export config (YAML)**. See [YAML Configuration](#yaml-configuration) for model-only and full configuration options.

![vmanomaly-ui-open-config-menu](vmanomaly-ui-open-config-menu.webp)

{{< available_from "v1.28.0" anomaly >}} **Example alerting rules are generated** based on the current UI configuration. Hit the "Example Alert" button in the Model Panel to access and copy/download an example of parametrized [vmalert](https://docs.victoriametrics.com/victoriametrics/vmalert/) alerting rule snippet in YAML format to finetune and use in production alerting setup. The rule fires when a streak reaches the configured minimum number of anomalous points; its evaluation interval divides the sampling step, and an explicit `last_over_time` window keeps sparse or slightly delayed scores visible.

> [!NOTE]
> {{< available_from "v1.34.1" anomaly >}} The generated rule assumes one regular write per step. Regenerate rules created by earlier versions: they missed streaks of exactly the configured minimum length, including single anomalous points.

For a production rule, add an [`investigation_url` annotation](#investigate-a-firing-alert) using the deployed model, scheduler, preset and query identities and the public vmanomaly URL. Keep these labels intact when adapting the generated expression.

![vmanomaly-ui-example-alert-btn](vmanomaly-ui-example-alert-btn.webp)

![vmanomaly-ui-example-alert-menu](vmanomaly-ui-example-alert-menu.webp)

## Tune a model

Open **Tune** {{< available_from "v1.31.0" anomaly >}} in the model card to try experimental shared parameter tuning. Choose **Marked anomalies** for supervised tuning using regions you mark on the query chart, or an expected anomaly rate (including **No anomalies**) for unsupervised tuning. Set the trial/time budget, run tuning, then review the suggested parameters and, for marked anomalies, the detection-quality report before **Apply and detect**.

![Tune model panel with objectives, trial budget, suggested candidate and detection-quality statistics](vmanomaly-ui-tune-model.webp)

For supervised tuning, use **Mark on chart** to select expected anomalous regions. Resize marks to adjust their boundaries and use the scope selector to choose which series they apply to.

![Chart marking mode with selected anomaly regions and the series-scope toolbar](vmanomaly-ui-mark-anomalies.webp)

Quality metrics count individual evaluated points. Because marked regions also guide tuning, use separate held-out data for an independent quality check. For multivariate models, a group timestamp is marked when any channel is marked. Channels do not count as separate detections. Check the report's evaluated coverage and replay settings when comparing results.

For peer models, scope marks to all or selected peer groups, or individual series. Quality counts are per peer and timestamp, while multivariate quality uses the joint decision. Applying a candidate retains non-optimized model settings and explicit query policies. Changing model type preserves shared domain-knowledge settings.

Prefer **Tune** to obtain a concrete configuration you can review and deploy. {{% available_from "v1.33.1" anomaly %}} The bundled UI no longer offers [`auto`](https://docs.victoriametrics.com/anomaly-detection/components/models/#autotuned) in the model picker. Existing configurations and links still load. Earlier UI versions show it in a separate selector group. Backend `auto` configurations remain supported for retuning during each fit.

## Peer-group investigation

Selecting the [`peer_outlier` model](https://docs.victoriametrics.com/anomaly-detection/components/models/#peer-outlier) {{< available_from "v1.31.0" anomaly >}} opens a dedicated results panel. It overlays peers and their learned accepted range, highlights qualified anomaly regions, and ranks individual peers with score histories. Select a peer to inspect its observations and range. Use **Show all** to return to the population.

![Peer-group investigation with a selected peer, accepted range and anomaly tooltip](vmanomaly-ui-peer-investigation.webp)

The group picker searches all labels, including hidden common labels. Its **Peak affected %** order compares the peak affected proportion in the visible window, then anomalous-peer count, region count and alphabetical labels. Common labels are shown once, and full labels remain available without expanding the layout indefinitely.

The **Affected peers** curve shows the percentage of reporting peers anomalous at each timestamp. Use anomaly scores to assess severity. Horizontal extent represents duration. All loaded groups share an adaptive vertical scale, which stays unchanged during group switches and zoom. Hover shows exact affected/reporting counts and percentages. This distinguishes a widespread event from an extreme value in only one peer, including when population size changes.

Use **Peer anomaly ranking** to filter peers by label or value and compare their anomaly regions and score histories. Color swatches match the plotted series.

![Peer anomaly ranking with label filtering, matching series colors and score histories](vmanomaly-ui-peer-ranking.webp)

In multivariate results, **Channels outside expected range** helps diagnose individual channel behavior. Use **Joint anomaly score** to identify multivariate anomalies. Individual channels may exceed their ranges without the joint score crossing its threshold.

## Changelog

<div class="collapse-group mb-3">

{{% collapse name="Release history" %}}

### v1.12.3
Released: 2026-12-16

Recommended vmanomaly version: [v1.34.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1341)

- IMPROVEMENT: Keep the browser responsive after anomaly detection over thousands of series. In tests with 5,000+ series, selecting a series and changing the threshold became up to 45x faster, the page used up to 2.5x less memory and rendered over 15x fewer DOM elements.
- IMPROVEMENT: Show the legend and peer ranking 100 rows at a time, with a "Showing N of M" indicator and a **Show more** button. Sorting and filtering still cover every row.
- IMPROVEMENT: In the [model wizard](https://docs.victoriametrics.com/anomaly-detection/ui/#model-panel), edit plain list settings such as `period`, `quantiles`, `forecast_at` and `groupby` as chips: press Enter to add a value and click × to remove it. YAML views, such as the **YAML** tab in **Edit config**, **Last run summary** and **Export config (YAML)**, still show a list.
- BUGFIX: Restore editing of the [STD](https://docs.victoriametrics.com/anomaly-detection/components/models/#seasonal-trend-decomposition) `period`, which stopped working after it gained list support in v1.34.0.
- BUGFIX: Show the hovered series' own anomaly score in the anomaly chart tooltip. When one query returned several series, the tooltip could show another series' score.
- BUGFIX: Show the true median in the legend and multivariate statistics. Previously, sorting numbers as text gave a median of 2 for 2, 10 and 9. For even counts, the median averages the two middle values.

### v1.12.2
Released: 2026-12-10

Recommended vmanomaly version: [v1.34.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1340)

- IMPROVEMENT: Remove [Holt-Winters and Isolation Forest](https://docs.victoriametrics.com/anomaly-detection/components/models/#removed-models) from model options, following their removal in vmanomaly v1.34.0. Multivariate Temporal Envelope replaces Isolation Forest in the multivariate model group. Shared links and [`ui_default_state`](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters) URLs that select a removed model still open, but detection stays unavailable until you choose another model.
- IMPROVEMENT: When a finished task's result has expired to free server memory (see [`server.max_task_results_bytes`](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters)), show the server's reason and ask to rerun the task, instead of leaving streamed partial results looking complete.

### v1.12.1
Released: 2026-11-26

Recommended vmanomaly version: [v1.33.2](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1332)

- IMPROVEMENT: Start detecting with pre-filled model defaults, without opening **Edit config** when no additional model settings are required. **Detect anomalies** becomes available once the model settings, input queries and time range are ready. It remains unavailable while settings are being checked or a detection is running. [Holt-Winters](https://docs.victoriametrics.com/anomaly-detection/components/models/#holt-winters) can infer its frequency from training data.
- IMPROVEMENT: See what needs attention before running detection: when **Detect anomalies** is unavailable, its tooltip explains the reason, including any required model settings still to fill in.
- IMPROVEMENT: Simplify model selection by removing [`auto`](https://docs.victoriametrics.com/anomaly-detection/components/models/#autotuned) from the picker. Use **Tune** to find parameters for the selected model. Existing configurations and links with `auto` still load.
- IMPROVEMENT: Refresh UI dependencies with cleanup and stability fixes.
- BUGFIX: Keep notifications visible above sheets and dialogs.

### v1.12.0
Released: 2026-11-19

Recommended vmanomaly version: [v1.33.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1330)

- IMPROVEMENT: Place **Advanced settings** and **More** beside **Detect anomalies** in the model row. Rename **Show current config** to **Last run summary**, and **Generated YAML** to **Export config (YAML)**.
- IMPROVEMENT: Always show configured business boundaries, with legend controls in single-series charts and bounds on expanded multivariate signals. **Streaks** remains in Advanced settings. A minimum length of `1` flags each anomalous point.
- FEATURE: Add **Work with results** and **Share results** [guided tours](#guided-tours), and a header **Copy link** button for the current view.
- BUGFIX: Improve tour positioning and recovery when a menu closes, and avoid scrolling to detection results after the user starts interacting with the page.

### v1.11.0
Released: 2026-11-04

Recommended vmanomaly version: [v1.32.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1320)

- FEATURE: Added [dynamic preset downloads](https://docs.victoriametrics.com/anomaly-detection/presets/#dynamic-presets) in Copilot, with YAML previews, draft requirements and validation warnings. Tool activity is collapsed between messages while approvals and files remain visible.
- FEATURE: Added guided tours for getting started and tuning with marked anomalies, using a built-in demo datasource. Tours restore the previous workspace when they end.
- FEATURE: Download query and anomaly results as JSON, with current-range selection and optional consistent privacy replacements.
- IMPROVEMENT: Added resizable query editors, searchable multi-select model options and query-alias chips with expressions available on hover or focus. Shared URLs preserve configurator visibility.
- BUGFIX: Improved query controls, chat progress and peer-history hover details. [AI Copilot](#ai-assistance) no longer automatically retries requests that exceed its conversation context limit.

### v1.10.0
Released: 2026-10-09

Recommended vmanomaly version: [v1.31.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1311) or newer, which fixes data fetching for peer-group models in periodic deployments.

- FEATURE: Added experimental [model tuning](#tune-a-model) with supervised marked-anomaly and unsupervised expected-anomaly-rate objectives, progress, suggested parameters and point-level detection-quality statistics for marked anomalies.
- FEATURE: Added [peer-group investigation](#peer-group-investigation), searchable group labels, accepted-range overlays, peer rankings and percentage activity with exact hover counts.
- IMPROVEMENT: Made **Tune** the preferred UI tuning workflow. Moved `auto` to its own final model-selector group with a planned UI removal notice. Backend `auto` configurations remain supported.
- IMPROVEMENT: Distinguished multivariate channel-range diagnostics from the joint anomaly decision.
- IMPROVEMENT: Prediction clipping defaults to enabled in the UI, while explicit opt-outs are preserved.
- IMPROVEMENT: Expanded theme-aware series colors, matched table swatches to plotted peers and improved accepted-range contrast.
- IMPROVEMENT: Simplified model/query controls, collapsed domain-knowledge defaults, and scrolled successful manual detection to the results header.
- BUGFIX: Preserved shared business settings across model changes and non-optimized settings when applying tuning candidates.
- BUGFIX: Aligned supervised replay with query policies and restored multivariate drag zoom across signal-selection modes.
- BUGFIX: Selected fresh results using each view's active ranking policy while preserving manual selections within the current results.
- BUGFIX: Fixed drag-selection focus changes, drawer-edge pointer actions, theme updates and asynchronous configuration highlighting.

### v1.9.2
Released: 2026-09-24

Recommended vmanomaly version: [v1.30.7](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1307)

- FEATURE: Added [incident investigation links](#investigate-a-firing-alert) for persisted results.
- IMPROVEMENT: Added configurable model choices through `server.ui_allowed_models`.
- BUGFIX: Changed generated alert rules from `>=` to `>` for anomaly-score thresholds and fixed metric selectors to preserve preset version suffixes.

### v1.9.1
Released: 2026-09-17

Recommended vmanomaly version: [v1.30.6](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1306)

- IMPROVEMENT: Reworked the Queries sheet's Server tab into a searchable list with model filters and badges, consistent row actions, and bulk actions that retain selections hidden by the current filter.
- IMPROVEMENT: Documented Queries-sheet keyboard shortcuts in the UI help.

### v1.9.0
Released: 2026-09-10

Recommended vmanomaly version: [v1.30.5](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1305)

- FEATURE: Added multiple named queries with per-query policies, preserved query sets, and model query selection.
- FEATURE: [AI Copilot usage details](#copilot-usage-and-estimated-cost) show per-response and conversation token totals, approximate costs, cached input, and provider/model information.
- FEATURE: Added the experimental multivariate investigation workspace with group selection, coordinated channels and joint anomaly scores.
- FEATURE: [AI Copilot](#ai-assistance) can suggest complete named query sets with aliases and individual business policies, and shared multivariate autotune configurations through compatible tools. Approved suggestions preserve policy inheritance and reject changes based on stale query state.

### v1.8.3
Released: 2026-08-27

Recommended vmanomaly version: [v1.30.4](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1304)

- IMPROVEMENT: Fresh anomaly investigations default to the online univariate Temporal Envelope, and the model selector lists online models before offline alternatives.

- BUGFIX: AI-suggested business settings remain synchronized with both the model wizard and the generated model configuration.

- BUGFIX: Advanced model drop-downs display the selected option label instead of the control's internal numeric option position while preserving correctly typed configuration values.

### v1.8.2
Released: 2026-08-13

vmanomaly version: [v1.30.2](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1302)

- BUGFIX: Fixed tenant discovery for VictoriaMetrics datasource URLs containing `/select/multitenant/prometheus`. The UI now loads available numeric tenants from `/admin/tenants` and can switch the datasource URL from `multitenant` to the selected tenant.

### v1.8.1
Released: 2026-08-06

vmanomaly version: [v1.30.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1301)

- IMPROVEMENT: Model settings are validated and normalized when applied. Invalid drafts remain open with actionable feedback, and advanced-setting summaries open the corresponding editor directly.

- BUGFIX: Server-query counts load when the query drawer opens, and numeric model fields preserve valid scalar and range values while reporting parsing errors on blur.

- BUGFIX: The anomaly visualization empty state now follows the active theme instead of using light-theme colors in dark mode.

- BUGFIX: Tenant selection now follows the datasource URL resolved by the server, avoiding an incorrect switch to tenant `0` when it is unavailable.

### v1.8.0
Released: 2026-07-23

vmanomaly version: [v1.30.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1300)

- FEATURE: UX Improvements, refreshed interface with clearer model and query forms, inline configuration previews, and fullscreen chart controls.

- FEATURE: Server (production-running) models and queries can be accessed and selected from the UI, with a new "Queries" button, while model selection now includes a drop-down for server-configured scheduled models in model wizard.

- IMPROVEMENT: Boosted [AI Copilot](#ai-assistance) stability and suggestions quality, aligned with MCP/skills toolset, and proper handling of canceled or incomplete tool calls.

- IMPROVEMENT: Added query prettification and stable value formatting, including platform-aware keyboard-shortcut hints.

- IMPROVEMENT: Results now visibly switch to an out-of-date state after the query, time range, or model configuration changes. The action updates to rerun detection and remains visible in both expanded and collapsed model views.

- IMPROVEMENT: Chart range navigation commits one query on interaction completion instead of issuing many intermediate requests.

- IMPROVEMENT: Compact consecutive identical [AI Copilot](#ai-assistance) tool calls, keep query/model/anomaly suggestions synchronized, and recover cleanly from canceled or incomplete tool calls.

- BUGFIX: Fixed exact UI backtesting across multiple fit cycles and for auto-tuned online wrappers, preventing *duplicate or missing predictions* while retaining causal model updates and restoration of compatible legacy auto-tuned state.

- BUGFIX: Kept automatic trailing-slash redirects for configured path prefixes and `/vmui` relative to the public origin, preventing internal backend hostnames from leaking through reverse proxies such as `vmauth`.

### v1.7.2
Released: 2026-06-25

vmanomaly version: [v1.29.7](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1297)

- FEATURE: Added controls for selecting server-configured scheduled models (drop-down inside [model wizard](#model-panel)) and browsing scheduled queries from the running vmanomaly instance ("Queries" button, "scheduled queries" tab).

- IMPROVEMENT: Surfaced datasource fetch failures from ad-hoc VMUI raw queries as query-level errors instead of returning a successful empty result that triggers a generic "No match" warning. Now the user can see the actual error message from the datasource (e.g. "unauthorized", "not found", etc.) and take appropriate action.

- BUGFIX: Fixed [UI/query-server](#settings-panel) handling of VictoriaMetrics datasource URLs that already include `/select/multitenant/prometheus`. Such URLs are now recognized as cluster datasource URLs, preserving the multitenant path when proxying VMUI requests and allowing `server.use_reader_connection_settings` to reuse [configured reader credentials for authenticated datasources](#authentication).

- BUGFIX: Fixed [settings](#settings-panel) inputs for server and datasource URLs so editing, deleting, or pasting text is no longer immediately reverted to the previous value before applying changes.

- BUGFIX: Fixed [model wizard](#model-panel) settings for [`IsolationForestModel`](https://docs.victoriametrics.com/anomaly-detection/components/models/#isolation-forest-multivariate) `contamination`, allowing decimal float values such as `0.1` or `0,1` to be typed or pasted without being collapsed to `0`, while preserving the `"auto"` value.

### v1.7.1
Released: 2026-06-11

vmanomaly version: [v1.29.5](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1295)

- FEATURE: Added bulk Apply/Decline actions for [Copilot](#ai-assistance) chat suggestions.

- BUGFIX: Fixed modal windows closing when the mouse is released outside the window during text selection.

- BUGFIX: Fixed tooltip hover behavior so tooltips do not disappear while the cursor moves into the hover content.

### v1.7.0
Released: 2026-05-15

vmanomaly version: [v1.29.4](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1294)

- FEATURE: Improved [AI Copilot](#ai-assistance) to 
  - support textual attachments, such as configuration files, query examples, model outputs, etc.
  - operate with current time when suggesting time range changes, e.g. "current month" or "from the beginning of the last month until now"
- FEATURE: improve infer jobs scheduled from UI to
  - run 2-100x faster for [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) depending on a configuration vs [1.6.1](#v161) timings
  - show stage-aware progress bar, e.g. "getting data", "fitting model", "inferring on chunk".
- IMPROVEMENT: "Advanced Options" design is improved, section is collapsed by default to save vertical space, yet can be encoded as always open in UI state URL.
- IMPROVEMENT: dropdowns in UI are now searchable and constrained in size for better UX, especially when many options are available (e.g. models list, tenants list, etc.).
- BUGFIX: in generated config ("Show Config" menu)
  - special YAML values (like `-.inf`, `.inf`, `.nan`) are now properly quoted and formatted to avoid JSON converting issues when copied to Kubernetes CRs, which previously led to rejection of the manifest before vmanomaly can consume it.
  - with Data Source selected as "Logs/Traces" `reader.class` is now correctly set to `vlogs` (previously `vm`) in generated config, when "model only" toggle is turned off.
- BUGFIX: now "Hide Common Labels" toggle in "Table View" works correctly and does not show common labels in the legend columns when turned on.
- BUGFIX: "Prettify query" now works correctly for "Metrics" datasources.

### v1.6.1
Released: 2026-04-16

vmanomaly version: [v1.29.3](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1293)

- IMPROVEMENT: Consecutive anomalies (when "streaks" option is enabled) are now grouped in the Visualization Panel as a single anomaly line instead of multiple dots for reduced visual noise and better representation of prolonged anomalous periods, while still showing the exact anomaly score and labels on hover.

- IMPROVEMENT: Raw query results now refresh automatically after time range changes. Yet anomaly detection results are preserved until "Detect Anomalies" button is hit again, to avoid recalculating anomalies on the new time range without explicit user action, which could be costly if the new time range is large and the model is complex.

- IMPROVEMENT: Table legend view is now enabled by default for sorting and filtering enablement.

- BUGFIX: Generated config and example alert outputs now preserve configured fit/infer values correctly and avoid invalid float-based duration strings in generated YAML, which could lead to data validation errors if copied to production configuration without adjustments.

- BUGFIX: Fixed multiple confusing anomaly UI behaviors around scheduler fields (fit_every, infer_every) and generated artifacts.

- BUGFIX: Chart y-axis range is now updating after legend series selection (regression introduced in v1.6.0).

### v1.6.0
Released: 2026-04-02

vmanomaly version: [v1.29.2](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1292)

- FEATURE: Now AI assistant can see and modify main UI components state (queries, time range, model configuration, etc.) to provide more contextual and accurate suggestions and actions.

- FEATURE: Added support for UI to use reader-wise settings (credentials, TLS, etc.) for connecting to data sources, which otherwise would require having `vmauth` in front of both UI and data sources, just for the UI to be able to connect to them. See [Authentication](#authentication) section for details.

### v1.5.1
Released: 2026-03-25

vmanomaly version: [v1.29.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1291)

- FEATURE: GCP/AWS/OpenRouter Copilot LLM providers are now supported in addition to OpenAI and Anthropic, for more choice and flexibility in AI assistance. See [AI Assistance](#ai-assistance) section for details on supported providers and configuration.

- BUGFIX: Now Visualization Panel correctly switches in between "query" and "detect" modes when respective buttons are hit in the [Visualization Panel](#visualization-panel), without showing stale results from the previous mode, once running anomaly detection task is explicitly cancelled (regression introduced in [v1.5.0](#v150)).

- BUGFIX: Fixed an issue with [crypto.randomUUID](https://developer.mozilla.org/en-US/docs/Web/API/Crypto/randomUUID) introduced in [v1.29.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1290) in [UI copilot](https://docs.victoriametrics.com/anomaly-detection/ui/#ai-assistance) that led to the front app showing a blank page.

### v1.5.0
Released: 2026-03-05

vmanomaly version: [v1.29.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1290)

- FEATURE: Allowed AI assistance use for documentation Q&A, model configuration suggestion and application, optionally backed by [MCP Server tools](https://github.com/VictoriaMetrics/mcp-vmanomaly/tree/main). Please refer to [AI Assistance](https://docs.victoriametrics.com/anomaly-detection/ui/#ai-assistance) section for details.
- FEATURE: Added filtering of timeseries in the Visualization Panel by labels and statistics (e.g. anomaly count) to focus on the most relevant series when many series are returned by the query.
- BUGFIX: Fixed missing datapoints in [BacktestingScheduler](https://docs.victoriametrics.com/anomaly-detection/components/scheduler/#backtesting-scheduler) windows combined with [exact mode](https://docs.victoriametrics.com/anomaly-detection/components/scheduler/#defining-inference-timeframe-1), leading to "gaps" in plotted predictions and scores.

### v1.4.3
Released: 2026-02-09

vmanomaly version: [v1.28.7](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1287)

- Update color palette in dark theme for more contrast and better visibility of anomalies and confidence intervals in the Visualization Panel.

- Align Model Panel content to improve layout for smaller screens and embedded documentation.

### v1.4.2
Released: 2026-01-17

vmanomaly version: [v1.28.5](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1285)

- Enable preconfigured default UI state via url-encoded `ui_default_state`, so `/vmui/` opens with the intended model settings, time range, query and other parameters. This improves user experience by allowing direct access to specific views without manual configuration each time. See [Default State](https://docs.victoriametrics.com/anomaly-detection/ui/#default-state) section for details.

- Enable autocomplete for VictoriaLogs / VictoriaTraces data sources in query input area.

### v1.4.1
Released: 2026-01-12

vmanomaly version: [v1.28.4](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1284)

- FEATURE: Allow `path_prefix` parameter to override the server's configured URL path prefix for all HTTP routes. This is useful when the UI is served behind a reverse proxy that modifies the base path. For example, if the server is configured with `path_prefix: /my-app`, accessing the UI at `/my-app/` will work correctly even if the proxy serves it at a different base path. It can be set in the `server` [section](https://docs.victoriametrics.com/anomaly-detection/components/server/#parameters) of the configuration file.

### v1.4.0
Released: 2025-12-11

vmanomaly version: [v1.28.2](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1282)

- FEATURE: Added an option to show **consecutive anomalies** (if N points in a row exceed anomaly threshold T) in the Visualization Panel, to reduce visual clutter when many anomalies are detected in a row. The option is available as "Streaks" button in the [Model Panel](#model-panel). Respective "streaks: N" stats appears in legend for each series. Example alerting rule's `for` parameter is adjusted accordingly if streaks are used.
- FEATURE: Timeseries are now sortable in the legend of the [Visualization Panel](#visualization-panel) by clicking on the respective column headers (both label- and statistics-based columns are supported, e.g., sort by series name, anomaly count).
- IMPROVEMENT: It's now possible to pre-configure datasource, so the UI users cannot re-configure datasource from UI or change its type. Suitable for internal team-serving deployments. Please refer to [pre-configured datasource](#pre-configured-datasource) section for details.

### v1.3.0
Released: 2025-12-01

vmanomaly version: [v1.28.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1281)

- FEATURE: [Forecasting mode](https://docs.victoriametrics.com/anomaly-detection/faq/#forecasting) is now available in the UI for models that support it (e.g., `Prophet`), allowing users to visualize model predictions into the future (alongside with confidence intervals). Please use "forecast offsets" parameter in the wizard to set the desired forecast horizon(s).
- IMPROVEMENT: Plot area in the Visualization Panel now supports vertical resizing by dragging its right bottom border, followed by respective recalculations of the tick grid of both y-axes.
- IMPROVEMENT: Added explicit versioning information in the UI footer, showing the current service and UI versions for easier tracking and debugging.
- IMPROVEMENT: Tooltips inside [model wizard menu](#model-panel) are now persistent upon (i) icon click and rendered as markdown. To close the tooltip, click outside of it or on the icon again.

### v1.2.0
Released: 2025-11-17

vmanomaly version: [v1.28.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1280)

- FEATURE: Added "exact" mode to use in combination with "infer every" control for [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) such as `mad_online` or `quantile_online`, to provide unbiased estimates of how production scheduler would perform anomaly detection on incoming data streams. In "exact" mode, the model is updated exactly at every "infer every" micro-batch interval, at a cost of increased computation time. See [model panel](#model-panel) for details.

- FEATURE: Added "Example Alert" button in the [Model Panel](#model-panel) to provide an example of parametrized [vmalert](https://docs.victoriametrics.com/victoriametrics/vmalert/) alerting rule snippet based on the current UI configuration.

- IMPROVEMENT: Added support for clipboard copy in addition to existing file download of the model/service configuration in YAML format from the [Model Panel](#model-panel) configuration menu.

### v1.1.0
Released: 2025-10-31

vmanomaly version: [v1.27.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1270)

> A bug, found in [v1.27.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1270) that prevents "Detect Anomalies" button ([model panel](#model-panel)) from working has been fixed in the patch release [v1.27.1](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1271). Please do the upgrade.

- FEATURE: Added support of auth headers, that can be forwarded from vmanomaly to datasources configured in the UI (VictoriaMetrics, VictoriaLogs), see [authentication](#authentication) for details.

- FEATURE: queries (`config.reader.queries.[xxx].expr` values) if [mixed mode is used](#mixed-usage) are read from the server reader config on the first UI initialization, to ease the exploration of existing production queries without the need to retype them in the UI. Press "show history" button next to "execute query" button (in the [Query Explorer](#query-explorer) section) and choose the tab "Server Queries".

- IMPROVEMENT: autocomplete of example parameters for model param fields by hitting Tab key in the [Model Settings wizard](#model-panel), e.g. hitting Tab in the "detection direction" field will cycle through the available options.

- IMPROVEMENT: anomaly threshold element on [Model Panel](#model-panel) is now reactive - no need to refit a model ("Detect Anomalies" button) to see the effect from changed anomaly threshold value.

- IMPROVEMENT: datasource value is initialized from the server reader config (on the first UI initialization) if [mixed mode is used](#mixed-usage). Can be reset to the default value anytime by hitting the "Reset to Default" button next to the datasource field in the [Settings Panel](#settings-panel).

### v1.0.0
Released: 2025-10-02

vmanomaly version: [v1.26.0](https://docs.victoriametrics.com/anomaly-detection/changelog/#v1260)

Initial public release of the vmanomaly UI.

{{% /collapse %}}

</div>
