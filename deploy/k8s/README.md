> Production now uses `auth/deploy/k8s-auth.yaml`: the auth gateway and Rudolfs
> storage run in one Pod, with storage bound only to loopback. The standalone
> Deployment here is intentionally scaled to zero. Do not scale it up or expose
> it; use the auth deployment instructions for current production operations.

# Initial Kubernetes deployment

Target namespace: `rudolfs-prod`. This first deployment uses one Linux AMD64 Pod, an ephemeral disk cache, and a ClusterIP service. There is no Ingress or public endpoint. ARM64 scheduling was rejected by all eight nodes; AMD64 scheduling succeeded, so this manifest targets AMD64. Recreate upgrades interrupt this single-replica service.

## Image

Registry instance: `crr-rm7rn5np348sryjq`.
Public push repository: `evolvent-docker-repository-registry.cn-hangzhou.cr.aliyuncs.com/evolvent-prod/rudolfs`.
VPC pull repository: `evolvent-docker-repository-registry-vpc.cn-hangzhou.cr.aliyuncs.com/evolvent-prod/rudolfs`.
Tag: `oss-b894e88-amd64`, built from source commit `b894e88`.
Published manifest digest: `sha256:fce59c1ead50e9d7b09b5c45159b5d5dd338014f9170827c9422b2992f60daa6`. The Deployment pins this digest.
VPC endpoint connectivity must be verified from the cluster; sharing an ACR instance does not by itself prove its network access rules permit this cluster.

## Inputs needed before applying

- Set `RUDOLFS_S3_BUCKET`, `RUDOLFS_S3_PREFIX`, endpoint and region in ConfigMap or an ignored local overlay. Use a dedicated validation prefix for the first smoke test.
- Prepare `rudolfs-registry` in this namespace, type `kubernetes.io/dockerconfigjson`, with pull access for the VPC registry hostname. If the cluster uses an ACR credential controller, use its administrator-provided configuration instead.
- Prepare `rudolfs-oss` in this namespace, type `Opaque`, with a `credentials` key containing an AWS shared-credentials file. `oss-secret.example.yaml` contains placeholders only and is not included in the Kustomization. Supply actual credentials through the approved private mechanism.
- Confirm resource quota and schedulable AMD64 capacity. Requests are 250m CPU, 256Mi memory and 256Mi ephemeral storage; limits are 2 CPU, 2Gi memory and 2Gi ephemeral storage. This is an initial functional-test configuration, not production capacity validation.
- Confirm HTTPS access to the Hangzhou internal S3 endpoint. The current Kubernetes default is `cn-hangzhou` with `https://s3.oss-cn-hangzhou-internal.aliyuncs.com`; use a same-region cluster network that can reach this endpoint. Local machines outside that network need the public S3 endpoint instead.

## Review and deploy

Always pass the intended kubeconfig and namespace explicitly. These commands assume the inputs above have been prepared:

```sh
kubectl --kubeconfig "$KUBECONFIG_FILE" kustomize deploy/k8s
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod apply --dry-run=server -k deploy/k8s
# Applying creates the Deployment, Service and ConfigMap.
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod apply -k deploy/k8s
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod rollout status deployment/rudolfs --timeout=5m
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod port-forward service/rudolfs 18089:80
```

Open `http://127.0.0.1:18089/`. Configure a disposable Git repository with `http://127.0.0.1:18089/api/test-org/test-project` as its LFS URL, push synthetic data, then verify a fresh clone and an empty-cache restart. Opening the API base path directly in a browser returns 404.

Credentials are mounted read-only. The application runs as UID/GID 10001 and does not mount a Kubernetes API token. The cache can be lost on Pod recreation; permanent LFS payloads remain in OSS. HTTP probes check the application listener, not end-to-end OSS access.

Rudolfs does not provide authentication or repository authorization. Configure access controls and TLS before exposing the service outside a trusted network. Ingress, persistent cache and multiple replicas can be added after the first end-to-end cluster validation.

## Running the Git LFS smoke test

With the port-forward running and Git LFS on PATH:

```sh
python3 deploy/k8s/smoke-test.py \
  --lfs-url http://127.0.0.1:18089/api/cluster-smoke/manual-test \
  --work-dir test-results/cluster-smoke-manual
```

The work directory must be new. The test uses synthetic 1 MiB and 8 MiB payloads, a local bare Git origin, one updated data version, fresh-clone SHA-256 checks, and historical checkout. Generated repositories and reports are ignored by Git. The test passes a 600-second LFS activity timeout and single-transfer concurrency through command-local options; it does not change global Git configuration. These settings accommodate the currently observed cross-region upload latency and are not a throughput guarantee.

The actual first rollout uses the ignored `deploy/.k8s-local` overlay, keeping the bucket and validation prefix separate from the generic example. Do not apply the generic base with `REPLACE_WITH_OSS_BUCKET` to the running deployment.

## First cluster validation (2026-12-03)

Deployment reached one Ready replica with the digest-pinned AMD64 image. Both Secrets were created privately; their contents are not in Git. Actual Git LFS upload, fresh-clone SHA-256 checks for 1 MiB and 8 MiB, historical version checkout and return to the latest version passed. Git origin was a local bare repository, not GitHub.

The 8 MiB upload through the local port-forward took about 392.4 seconds. An independent in-cluster client also observed slow uploads (1 MiB about 38.9 seconds), so the observed delay is not solely caused by the local port-forward. Cluster workers are in Hangzhou and the test OSS endpoint is US East. Validate same-region storage and capacity before wider use; these are functional checks, not a production throughput benchmark.

After recreating the Pod, logs confirmed zero prepopulated cache entries. A 1 MiB object was restored from OSS in about 3.0 seconds and passed SHA-256; the next cached read took about 0.09 seconds. Cold recovery of the 8 MiB object was not measured in this rollout. The auxiliary test Job was removed, and incomplete multipart uploads created by interrupted tests were scoped for cleanup. Completed synthetic test objects were retained.

## Hangzhou storage validation (2026-12-04)

After the administrator updated the ACK `rudolfs-oss` Secret, prefix-scoped listing, writes, multipart upload and full-download SHA-256 checks succeeded over the Hangzhou internal S3 endpoint. The running deployment was switched using the ignored local overlay and recreated to load the new credentials and configuration. The object prefix is `rudolfs-prod/`; previous US East test data was not migrated or deleted.

The same Git LFS validation path passed 1 MiB/8 MiB uploads, a second data version, fresh cloning, pointer-only Git storage and historical version checkout. The 8 MiB upload measured about 0.84 seconds, versus 392.4 seconds in the previous US East run. The initial push of both objects took 1.42 seconds and a fresh clone took 0.73 seconds. These are individual functional measurements rather than a load benchmark.

A second Pod recreation confirmed zero prepopulated cache entries. Cold downloads of 1 MiB and 8 MiB completed in about 0.21 and 0.20 seconds, respectively, with full SHA-256 verification. Repeated cached reads also passed. The temporary verification Job was deleted; completed synthetic objects remain in test prefixes. No credential values were copied into repository files or logs.
