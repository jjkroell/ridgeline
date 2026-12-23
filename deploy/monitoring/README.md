# Ridgeline in Grafana

Ridgeline serves a Prometheus `/metrics` page when `metricsListen` is set in its config. Everything on
it comes from memory (counters the daemon already keeps); a scrape never queries the database.

- Prod (VM): `"metricsListen": ":9464"` in `deploy/config.json`; compose publishes it to the VM's
  `127.0.0.1:9464` only. The monitoring box reaches it with `ridgeline-metrics-tunnel.service`
  (SSH, local `127.0.0.1:19464`).
- Dev (local `ridgeline.service`): `"metricsListen": "127.0.0.1:9465"`.

The Prometheus and Grafana themselves live with the TDOA console (`console/deploy/monitoring` in that
repo), which loads other projects' files from `EXTRA_SCRAPE_DIR` and `EXTRA_DASHBOARDS_DIR`:

    cp ridgeline-scrape.yml        "$EXTRA_SCRAPE_DIR"/
    mkdir -p "$EXTRA_DASHBOARDS_DIR"/Ridgeline
    cp dashboards/ridgeline.json   "$EXTRA_DASHBOARDS_DIR"/Ridgeline/

What it shows: mesh health score, channel use, active observers, packets per minute by type and route,
per-observer packets and silence, MQTT link, ingest queue and wait, packets dropped or held,
database write time (the early warning for the database falling behind), HTTP requests and time by
route, and Go memory.
