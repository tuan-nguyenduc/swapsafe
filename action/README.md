# swapsafe GitHub Action

Runs swapsafe against two endpoints and fails the build when the Gateway
answers differently from ingress-nginx.

Needs swapsafe v0.1.4 or newer, which is where `--output <format>=<file>`
arrived.

```yaml
- uses: tuan-nguyenduc/swapsafe/action@v0.1.4
  with:
    version: v0.1.4                       # pin it
    baseline: 203.0.113.10
    candidate: 203.0.113.20
    ingress-file: manifests/ingress.yaml
    httproute-file: manifests/httproute.yaml
```

## Annotating the pull request

swapsafe writes SARIF; uploading it is left to you, so this action never needs
`security-events: write` of its own.

```yaml
name: gateway-parity

on: pull_request

permissions:
  contents: read

jobs:
  swapsafe:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      security-events: write   # only for the upload below
    steps:
      - uses: actions/checkout@v7
        with:
          persist-credentials: false

      - uses: tuan-nguyenduc/swapsafe/action@v0.1.4
        id: swapsafe
        continue-on-error: true          # let the upload run before we fail
        with:
          version: v0.1.4
          baseline: ${{ vars.INGRESS_NGINX_ADDRESS }}
          candidate: ${{ vars.GATEWAY_ADDRESS }}
          ingress-file: manifests/ingress.yaml
          httproute-file: manifests/httproute.yaml
          fail-on: major

      - uses: github/codeql-action/upload-sarif@v4
        if: always()
        with:
          sarif_file: ${{ steps.swapsafe.outputs.sarif-file }}

      - name: Fail on findings
        if: steps.swapsafe.outputs.exit-code != '0'
        run: exit 1
```

`continue-on-error` plus the explicit failure at the end is the part worth
copying: without it, a run that finds something stops the job before the
annotations are uploaded, and the reviewer sees a red build with nothing on
the diff explaining it.

## Reading from a cluster

The runner needs a kubeconfig already in place — `azure/login` and
`azure/aks-set-context`, `aws-actions/configure-aws-credentials` and
`aws eks update-kubeconfig`, or whatever your cluster needs. swapsafe only
ever lists Ingress and HTTPRoute.

```yaml
- uses: tuan-nguyenduc/swapsafe/action@v0.1.4
  with:
    baseline: ${{ vars.INGRESS_NGINX_ADDRESS }}
    candidate: ${{ vars.GATEWAY_ADDRESS }}
    from-cluster: true
    namespace: shop
    ingress-class: nginx
```

## Inputs

| Input | Default | |
| --- | --- | --- |
| `version` | `latest` | Release to run. Pin it. |
| `baseline` | — | ingress-nginx address. Required. |
| `candidate` | — | Gateway address. Required. |
| `ingress-file` | | Manifest holding the Ingress objects. |
| `httproute-file` | | Manifest holding the HTTPRoute objects. |
| `from-cluster` | `false` | Read from the cluster instead of files. |
| `namespace` | | Namespace to read. |
| `selector` | | Label selector. |
| `ingress-class` | | Keep only Ingresses on this class. |
| `fail-on` | `critical` | Severity that fails the step. |
| `sarif-file` | `swapsafe.sarif` | Where the SARIF report is written. |
| `junit-file` | | Where the JUnit report is written, if you want one. |
| `args` | | Extra flags, for anything not listed here. |

## Outputs

| Output | |
| --- | --- |
| `sarif-file` | Path to the SARIF report. |
| `exit-code` | `0` clean, `2` findings reached `fail-on`. |

## What it does to your cluster

Nothing. swapsafe is read-only: it sends GET, HEAD and OPTIONS at 20 requests
per second per endpoint, and never writes to a cluster. The binary it
downloads is checked against the release's `checksums.txt` before it runs.
