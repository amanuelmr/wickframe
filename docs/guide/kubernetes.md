# Kubernetes

The Helm chart in [deploy/helm/wickframe](../../deploy/helm/wickframe) runs
Wickframe in server mode as one pod. It uses SQLite on a persistent volume or an
external PostgreSQL. Releases after v0.4.0 publish the chart, signed, to
`oci://ghcr.io/amanuelmr/charts/wickframe`, with the same version as the image.

Wickframe runs only one replica, with either database. Real-time updates fan
out within one process (ADR-0008), and SQLite allows one writer. The chart
replaces the pod with the Recreate strategy, so an upgrade or a moved node means
a short outage.

## Secrets

The chart never creates Secrets; it reads them from Secrets you create:

```bash
kubectl create secret generic wickframe \
  --from-literal=secret-key="$(openssl rand -base64 32)"
```

The secret key seals data source credentials, so back it up: without it they
cannot be read. For PostgreSQL, add the DSN to the same Secret or another one
(`--from-literal=dsn='postgres://…'`), and for single sign-on, the OIDC client
secret (`--from-literal=client-secret=…`). Each reaches the container as an
environment variable, never as a file.

## Install

```bash
VERSION=0.5.0
cosign verify "ghcr.io/amanuelmr/charts/wickframe:$VERSION" \
  --certificate-identity "https://github.com/amanuelmr/wickframe/.github/workflows/release.yml@refs/tags/v$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# SQLite on a 1 GiB volume
helm install wickframe oci://ghcr.io/amanuelmr/charts/wickframe --version "$VERSION" \
  --set secretKey.existingSecret=wickframe

# or an external PostgreSQL 16+
helm install wickframe oci://ghcr.io/amanuelmr/charts/wickframe --version "$VERSION" \
  --set secretKey.existingSecret=wickframe \
  --set database.driver=postgres --set database.postgres.existingSecret=wickframe
```

From a checkout, use `deploy/helm/wickframe` in place of the OCI reference.
Then follow the printed notes: forward the port, open
<http://127.0.0.1:7317/setup> and enter the setup token from the pod's log.

## Values

| Value | Default | Meaning |
|---|---|---|
| `secretKey.existingSecret`, `.key` | required, `secret-key` | The Secret holding the secret key |
| `database.driver` | `sqlite` | `sqlite` or `postgres` |
| `database.postgres.existingSecret`, `.key` | `""`, `dsn` | The Secret holding the DSN; required with `postgres` |
| `oidc.existingSecret`, `.key` | `""`, `client-secret` | The Secret holding the OIDC client secret |
| `env` | `WICKFRAME_SOURCES: binance` and a 5 s shutdown delay | Any [configuration key](configuration.md) as its environment variable |
| `extraEnv` | `[]` | More environment variables, such as ones read from other Secrets |
| `persistence.*` | enabled, 1Gi, ReadWriteOnce | The SQLite volume, or `existingClaim`. It is kept when the release is uninstalled |
| `image.tag`, `image.digest` | the chart's appVersion | Pin a digest in production |
| `ingress.*` | disabled | An Ingress to the Service |
| `serviceMonitor.*` | disabled | A Prometheus Operator ServiceMonitor for `/metrics` |
| `podDisruptionBudget.*` | disabled, `maxUnavailable: 1` | A PodDisruptionBudget. With one replica, `maxUnavailable: 0` blocks node drains |
| `resources` | 100m CPU and 128Mi requested, 512Mi limit | Container resources |

With an Ingress, set `env.WICKFRAME_SERVER_PUBLIC_URL` to the URL users open,
such as `https://charts.example.test`. Wickframe answers 421 to any other host
name, and the session cookie needs https. If the Ingress controller sets
`X-Forwarded-For`, list its pod CIDR in `env.WICKFRAME_SERVER_TRUSTED_PROXIES`.

The pod runs as the image's non-root user with a read-only root filesystem, no
capabilities, the RuntimeDefault seccomp profile and no service account token.
Startup waits for migrations; liveness uses `/livez` and readiness `/readyz`.
