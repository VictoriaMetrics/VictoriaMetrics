---
build:
  list: never
  publishResources: false
  render: never
sitemap:
  disable: true
---

```mermaid
---
config:
  block:
    padding: 14
  themeVariables:
    edgeLabelBackground: "#dfe2e9"
---
block-beta
  columns 5
  ne["node-exporter"] space vmagent["vmagent"] space:2
  space:5
  vmanomaly["vmanomaly"] space vm["VictoriaMetrics"] space grafana["Grafana"]
  space:5
  space:2 vmalert["vmalert"] space:2
  space:5
  space:2 am["Alertmanager"] space:2

  vmagent -- "Scrape metrics" --> ne
  vmagent -- "Push metrics" --> vm
  vm --> vmanomaly
  vmanomaly -- "Read metrics,<br/>write anomaly scores" --> vm
  vm -- "Visualize" --> grafana
  vm -- "Evaluate rules on anomaly scores" --> vmalert
  vmalert -- "Send alerts" --> am
```
