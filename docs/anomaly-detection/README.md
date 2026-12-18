---
build:
  list: never
  publishResources: false
  render: never
sitemap:
  disable: true
---

[VictoriaMetrics Anomaly Detection](https://victoriametrics.com/products/enterprise/anomaly-detection/) (`vmanomaly`) is a service that adapts as your systems change. It **learns how each signal normally behaves** from the history you already store, **scores how unusual every new data point is**, and keeps adjusting as new data arrives. It is part of [VictoriaMetrics Enterprise](https://victoriametrics.com/products/enterprise/) and runs in your own environment.

Static thresholds compare raw values with one fixed number, so they need retuning whenever traffic grows, a seasonal pattern shifts, or a release moves the baseline. `vmanomaly` compares each value with what is expected at that moment and writes a **unified, interpretable [anomaly score](https://docs.victoriametrics.com/anomaly-detection/faq/#what-is-anomaly-score)** back to VictoriaMetrics. Every model uses the same scale, where values up to `1` are normal and values above `1` are anomalous, so **one rule, `anomaly_score > 1`**, works across services, units, and scales, and stays valid over time.

The result is **less alert maintenance and earlier, meaningful detection**: fewer thresholds to handcraft and revisit, and alerts for changes that fixed thresholds miss. Alerting, dashboards, and routing stay in your existing stack, such as [vmalert](https://docs.victoriametrics.com/victoriametrics/vmalert/), Alertmanager, and Grafana. Detection is done by machine learning models that you can inspect and configure, and opt-in [AI assistance](https://docs.victoriametrics.com/anomaly-detection/faq/#can-ai-help-configure-vmanomaly) helps with setup and ongoing maintenance.


## What does it do?

`vmanomaly` **periodically scores new data points** of the queries you select: metrics from [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/) or Prometheus, or metrics derived from logs and traces with [LogsQL stats queries](https://docs.victoriametrics.com/anomaly-detection/components/reader/#victorialogs-reader) over [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) or [VictoriaTraces](https://docs.victoriametrics.com/victoriatraces/).

> [!NOTE]
> `vmanomaly` can use both single-node and cluster versions of VictoriaMetrics/VictoriaLogs/VictoriaTraces as a data source, and is compatible with both open source and Enterprise versions of them. `vmanomaly` itself is an Enterprise component that requires licensing, see [licensing options](https://docs.victoriametrics.com/anomaly-detection/quickstart/#licensing).

Key functions:
- **Learns normal behavior** - [built-in models](https://docs.victoriametrics.com/anomaly-detection/components/models/#built-in-models) cover trends, daily and weekly cycles, holidays, and level shifts, depending on the model you choose, and [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) keep learning as new data arrives.
- **Scores every new point on the same scale** - each model [writes](https://docs.victoriametrics.com/anomaly-detection/components/models/#vmanomaly-output) `anomaly_score`, plus the expected value and range where the model provides them, so one alert rule fits every signal.
- **Works with the tools you already use** - results are stored in VictoriaMetrics as regular time series for **alerting, visualization, and investigation**, for example with [vmalert](https://docs.victoriametrics.com/victoriametrics/vmalert/), Grafana, and the [vmanomaly UI](https://docs.victoriametrics.com/anomaly-detection/ui/).

The diagram below illustrates how `vmanomaly` fits into an observability setup, such as detecting anomalies in metrics collected by `node_exporter`:

{{% content "vmanomaly-pipeline-diagram.md" %}}

## How does it work?

VictoriaMetrics Anomaly Detection **fits machine learning models**, either [built-in](https://docs.victoriametrics.com/anomaly-detection/components/models/#built-in-models) or [custom](https://docs.victoriametrics.com/anomaly-detection/components/models/#custom-model-guide) for your specific needs, on your [input](https://docs.victoriametrics.com/anomaly-detection/components/reader/) data and keeps them up to date: by periodic re-fitting or with [online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) that update with every new data point. This keeps the default cut-off (`anomaly_score == 1`), which separates **normal** (`≤ 1`) from **anomalous** (`> 1`) data points, **relevant over time**.

- **Automated anomaly scoring** - models calculate [anomaly scores](https://docs.victoriametrics.com/anomaly-detection/faq/#what-is-anomaly-score) for new data points based on a predefined [schedule](https://docs.victoriametrics.com/anomaly-detection/components/scheduler/).
- **Simplified alerting** - alerts can be triggered using **straightforward thresholds** (such as `anomaly_score > 1`), reducing complexity in observability setups.
- **Additional model outputs** - beyond anomaly scores, models provide [supplementary outputs](https://docs.victoriametrics.com/anomaly-detection/components/models/#vmanomaly-output), including:
  - **Point estimates** (`yhat`)  
  - **Confidence intervals** (`[yhat_lower, yhat_upper]`)  
  These outputs are stored next to the observed value, making it easier to **visually inspect anomalies**, for example in the [vmanomaly UI](https://docs.victoriametrics.com/anomaly-detection/ui/) or the respective [Grafana dashboards](https://docs.victoriametrics.com/anomaly-detection/presets/#grafana-dashboard).

{{% content "components/vmanomaly-components-diagram.md" %}}

## Key benefits

`vmanomaly` helps teams **spend less time maintaining alerting rules** and **catch meaningful changes earlier**:

- **Less alert maintenance** - one score rule works across services, units, and scales, instead of retuning thresholds on raw values. Seasonal patterns and new baselines are absorbed by the model, so rules don't need rewriting after every release or growth spurt. Per query, you can set the [harmful direction](https://docs.victoriametrics.com/anomaly-detection/components/models/#detection-direction), the [valid data range](https://docs.victoriametrics.com/anomaly-detection/components/models/#score-outside-data-range), and the [smallest deviation that matters](https://docs.victoriametrics.com/anomaly-detection/components/models/#minimal-deviation-from-expected).

- **Earlier, meaningful detection** - each value is judged in context: the same value can be normal at noon and anomalous at 3 a.m. It also catches changes that fixed thresholds stay silent about: if a release moves CPU usage from 20% to 50% (2.5x), a rule that fires only above 90% never triggers, and the shift is noticed only if someone happens to open the dashboard. The anomaly score flags the jump when it happens, and the model then adapts as the new level becomes normal. Anomalies are detected in **trending, seasonal, or dynamically scaling data**, where **fixed thresholds and simpler models usually fail**. Use [univariate models](https://docs.victoriametrics.com/anomaly-detection/components/models/#univariate-models) for each metric independently, [multivariate models](https://docs.victoriametrics.com/anomaly-detection/components/models/#multivariate-models) for relationships across related metrics, or [peer-group models](https://docs.victoriametrics.com/anomaly-detection/components/models/#peer-group-models) {{% available_from "v1.31.0" anomaly %}} to find unusual members among comparable replicas or hosts, even as membership changes.

- **Faster investigation, ready for agents** - the score, plus the expected value and range where the model provides them, are stored alongside the observed value, and the vmanomaly UI helps [investigate a firing alert](https://docs.victoriametrics.com/anomaly-detection/ui/#investigate-a-firing-alert) with its scores, model, and incident window. The optional [UI Copilot](https://docs.victoriametrics.com/anomaly-detection/ui/#ai-assistance), [MCP server](https://docs.victoriametrics.com/ai-tools/#vmanomaly-mcp-server), and [agent skills](https://docs.victoriametrics.com/ai-tools/#agent-skills) work with the same data, and every suggestion is readable YAML that you review before deploying.

- **Your stack, your data** - read from VictoriaMetrics, Prometheus, VictoriaLogs, or VictoriaTraces, open source or Enterprise, while vmalert, Alertmanager, and Grafana stay in place. `vmanomaly` runs in your environment with Docker, Helm, or the VictoriaMetrics Operator. [Online models](https://docs.victoriametrics.com/anomaly-detection/components/models/#online-models) avoid refetching long history and keep their state across restarts in [stateful deployments](https://docs.victoriametrics.com/anomaly-detection/components/settings/#state-restoration). [Estimate resources](https://docs.victoriametrics.com/anomaly-detection/faq/#resource-consumption-of-vmanomaly) before rollout, then [shard and replicate](https://docs.victoriametrics.com/anomaly-detection/scaling-vmanomaly/) as coverage grows.

## Practical guides and installation

Get started with VictoriaMetrics Anomaly Detection by following our guides and installation options:

- **Quickstart**: Learn how to quickly set up `vmanomaly` by following the [Quickstart Guide](https://docs.victoriametrics.com/anomaly-detection/quickstart/).
- **Model selection**: [Choose a model for your metrics](https://docs.victoriametrics.com/anomaly-detection/guides/model-selection/) with practical examples and copyable recipes.
- **UI**: Explore anomaly detection configurations through the [vmanomaly UI](https://docs.victoriametrics.com/anomaly-detection/ui/).
- **AI-assisted setup (optional)**: Use the [UI Copilot](https://docs.victoriametrics.com/anomaly-detection/ui/#ai-assistance), [vmanomaly MCP server](https://docs.victoriametrics.com/ai-tools/#vmanomaly-mcp-server), or [agent skills](https://docs.victoriametrics.com/ai-tools/#agent-skills) to inspect time-series characteristics, select and autotune models, and generate validated configurations.
- **Integration**: Integrate anomaly detection into your existing observability stack. Find detailed steps [here](https://docs.victoriametrics.com/anomaly-detection/guides/guide-vmanomaly-vmalert/).
- **Anomaly Detection Presets**: Enable anomaly detection on predefined sets of metrics. Learn more [here](https://docs.victoriametrics.com/anomaly-detection/presets/).

- **Installation Options**: Choose the installation method that best fits your infrastructure:
    - **Docker Installation**: Ideal for containerized environments. Follow the [Docker Installation Guide](https://docs.victoriametrics.com/anomaly-detection/quickstart/#docker).
    - **Helm Chart Installation**: Recommended for Kubernetes deployments. See the [Helm chart docs](https://docs.victoriametrics.com/helm/victoria-metrics-anomaly/).
    - **Kubernetes Custom Resource**: If you are using [VM Operator](https://docs.victoriametrics.com/operator/), deploy `vmanomaly` using the [custom resource guide](https://docs.victoriametrics.com/operator/resources/vmanomaly/).

- **High Availability**: See how to enable [horizontal scalability](https://docs.victoriametrics.com/anomaly-detection/scaling-vmanomaly/#horizontal-scalability) and [high availability](https://docs.victoriametrics.com/anomaly-detection/scaling-vmanomaly/#high-availability) for `vmanomaly` service [here](https://docs.victoriametrics.com/anomaly-detection/scaling-vmanomaly/)

- **Self-Monitoring**: Ensure `vmanomaly` is functioning optimally, using provided Grafana dashboards and alerting rules to track service health and operational metrics. Find the guide [here](https://docs.victoriametrics.com/anomaly-detection/self-monitoring/).

- **Migration**: For information on migrating between different versions of `vmanomaly`, please refer to the [Migration section](https://docs.victoriametrics.com/anomaly-detection/migration/) for compatibility considerations and steps for a smooth transition.

> `vmanomaly` is an Enterprise component that requires licensing. See [licensing options](https://docs.victoriametrics.com/anomaly-detection/quickstart/#licensing), or [request a trial](https://victoriametrics.com/products/enterprise/trial/).

## Key Components
Explore the [integral components](https://docs.victoriametrics.com/anomaly-detection/components/) that define VictoriaMetrics Anomaly Detection:
- [Models](https://docs.victoriametrics.com/anomaly-detection/components/models/)
- [Reader](https://docs.victoriametrics.com/anomaly-detection/components/reader/)
- [Scheduler](https://docs.victoriametrics.com/anomaly-detection/components/scheduler/)
- [Writer](https://docs.victoriametrics.com/anomaly-detection/components/writer/)
- [Monitoring](https://docs.victoriametrics.com/anomaly-detection/components/monitoring/)

## Deep Dive into Anomaly Detection
Enhance your knowledge with our handbook on Anomaly Detection & Root Cause Analysis and stay updated:
* Anomaly Detection Handbook
    - [Introduction to Time Series Anomaly Detection](https://victoriametrics.com/blog/victoriametrics-anomaly-detection-handbook-chapter-1/)
    - [Types of Anomalies in Time Series Data](https://victoriametrics.com/blog/victoriametrics-anomaly-detection-handbook-chapter-2/)
    - [Techniques and Models for Anomaly Detection](https://victoriametrics.com/blog/victoriametrics-anomaly-detection-handbook-chapter-3/)
* Follow the [`#anomaly-detection`](https://victoriametrics.com/tags/anomaly-detection/) tag in our blog

## Product Updates
Stay up-to-date with the latest improvements and features in VictoriaMetrics Anomaly Detection, and the rest of our products on our [blog](https://victoriametrics.com/tags/product-updates/).

## Frequently Asked Questions (FAQ)
Got questions about VictoriaMetrics Anomaly Detection? Chances are, we've got the answers ready for you. 

Dive into [our FAQ section](https://docs.victoriametrics.com/anomaly-detection/faq/) to find responses to common questions.

## Get in Touch

To see how [VictoriaMetrics Anomaly Detection](https://victoriametrics.com/products/enterprise/anomaly-detection/) fits your alerts and data:

- [Request a trial](https://victoriametrics.com/products/enterprise/trial/) to evaluate `vmanomaly` on your own data. A trial license also unlocks the other [Enterprise features](https://victoriametrics.com/products/enterprise/).
- [Book a demo](https://victoriametrics.com/contact-us/) to walk through your use case with our team.

---
Our [CHANGELOG is just a click away](https://docs.victoriametrics.com/anomaly-detection/changelog/), keeping you informed about the latest updates and enhancements.
