---
layout: home
title: Loom documentation
titleTemplate: Database proxy documentation

hero:
  name: Loom
  text: Database visibility without code changes.
  tagline: One binary between your application and your database. Observe real queries, control pooling and routing, and keep every advanced feature explicit.
  actions:
    - theme: brand
      text: Get started
      link: /guide/getting-started
    - theme: alt
      text: Configuration reference
      link: /reference/configuration
    - theme: alt
      text: View on GitHub
      link: https://github.com/amirzre/loom

features:
  - title: Zero code changes
    details: Keep your existing database driver, queries, and authentication flow. Change only the connection host and port.
    link: /guide/introduction
    linkText: Why Loom?
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 13a5 5 0 0 0 7.07 0l2.83-2.83a5 5 0 0 0-7.07-7.07L11 5"/><path d="M14 11a5 5 0 0 0-7.07 0L4.1 13.83a5 5 0 0 0 7.07 7.07L13 19"/></svg>'
  - title: Query insights
    details: Normalized query shapes, decomposed client/queue/backend latency, slow thresholds, anomaly baselines, and bounded history.
    link: /guide/query-insights
    linkText: Explore query insights
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 19V5"/><path d="M4 19h16"/><path d="m7 15 3-4 3 2 5-6"/><circle cx="18" cy="7" r="1"/></svg>'
  - title: Embedded dashboard
    details: A bundled Svelte interface with authenticated live query streaming, pool health, backend totals, and dark or light themes.
    link: /guide/dashboard
    linkText: Open dashboard guide
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="14" rx="2"/><path d="M8 21h8M12 18v3"/><path d="M7 12h3l2-4 2 6 2-3h2"/></svg>'
  - title: Routing & health
    details: Separate read and write traffic across named targets with health probes, fallback policy, and per-client read-after-write consistency.
    link: /guide/routing
    linkText: Plan your topology
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="5" cy="12" r="2"/><circle cx="19" cy="5" r="2"/><circle cx="19" cy="19" r="2"/><path d="M7 11.5 17 6M7 12.5 17 18"/></svg>'
  - title: Explicit safety controls
    details: Client and backend TLS policies, authenticated admin listener, signed webhooks, and TTL caching that is off by default.
    link: /operations/security
    linkText: Review security model
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3 5 6v6c0 4.2 2.9 7.7 7 9 4.1-1.3 7-4.8 7-9V6l-7-3Z"/><path d="m9 12 2 2 4-4"/></svg>'
  - title: Built-in benchmarking
    details: Compare direct database and through-Loom latency with bounded workers, warmup, percentiles, and text or JSON reports.
    link: /guide/benchmarking
    linkText: Measure your workload
    icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4v16"/><path d="M7 8h10"/><path d="M7 16h10"/><path d="M4 12h16"/></svg>'
---

<HomeShowcase />

<div class="home-quickstart">

## Try it locally

This quickstart uses the current PostgreSQL adapter and the repository's disposable PostgreSQL 18 database.

::: code-group

```bash [macOS / Linux]
export LOOM_DEV_POSTGRES_PORT="${LOOM_DEV_POSTGRES_PORT:-5432}"
docker compose up -d --wait postgres
go build -o bin/loom ./cmd/loom

export LOOM_BACKEND_DSN="postgres://loom:loom@127.0.0.1:${LOOM_DEV_POSTGRES_PORT}/loomdev?sslmode=disable"
cat > config.yaml <<'YAML'
listen: "127.0.0.1:15432"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
log: {level: info, format: text}
YAML

./bin/loom validate-config -config config.yaml
./bin/loom run -config config.yaml
```

```powershell [Windows PowerShell]
go build -o bin/loom.exe ./cmd/loom

$env:LOOM_BACKEND_DSN = "postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable"
@"
listen: "127.0.0.1:15432"
backend:
  dsn: "`${LOOM_BACKEND_DSN}"
log: {level: info, format: text}
"@ | Set-Content config.yaml

.\bin\loom.exe validate-config -config config.yaml
.\bin\loom.exe run -config config.yaml
```

:::

Then connect with your existing PostgreSQL client: `psql -h 127.0.0.1 -p 15432 -U loom -d loomdev`.

Read the [five-minute quickstart](/guide/getting-started) for readiness checks,
benchmarking, and graceful shutdown, or jump straight to the
[configuration reference](/reference/configuration).

</div>
