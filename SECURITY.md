# Security policy

Loom is in the database request path. Authentication bypass, secret exposure,
cross-session state or data leakage, and remotely triggerable resource exhaustion
are security concerns. Report them privately before publishing a reproduction.

## Reporting a vulnerability

If private vulnerability reporting is enabled on this repository, use
[Report a vulnerability](https://github.com/amirzre/loom/security/advisories/new).
That link depends on a GitHub repository setting; this file does not claim it has
been enabled. If the private form is unavailable, open a minimal public issue asking
for a private reporting channel, without exploit details, affected credentials,
private endpoints, or production data. A maintainer should arrange a private channel
before you share a detailed reproduction. Do not post passwords or tokens in an issue.

Provide the affected Loom commit or version, OS and PostgreSQL version, expected and
actual security boundary, a minimal reproduction on disposable data, impact, and any
suggested mitigation. Keep database and client identities and confidential SQL
redacted. There is no response-time SLA or bug-bounty promise.

## Support and disclosure

Security fixes target main and the latest published release when one exists.
Older release lines do not yet have a long-term support policy. Prereleases remain
prereleases; a downloadable binary is not a claim of production certification.
Coordinate disclosure timing with maintainers while a fix and advisory are prepared.
Maintainers should enable private vulnerability reporting before inviting public use.

## Current boundaries

- Default direct SQL mode relays PostgreSQL authentication. Pooled SQL mode currently
  requires an explicit client-auth opt-out and is for isolated development only.
- Admin authentication is separate from SQL clients. Configure TLS and Bearer
  credentials for admin data; default-disabled admin is not a public control plane.
- Remote SQL and backend links require explicit TLS policies; review the documented
  legacy plaintext defaults before deployment.
- Unix private credential files enforce mode permissions. Windows must use an
  environment-sourced bcrypt hash; Unix chmod is not Windows ACL verification.
- Optional query parameter capture can retain application data; it is disabled by
  default and live streams always omit parameters. Debug logs still require careful
  handling. Cache hits can be stale after writes until TTL or eviction.

See [configuration](config.example.yml) and
[consistency and deployment limits](README.md#consistency-and-deployment-limits).
