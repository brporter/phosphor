# Production telemetry

The app exports OTLP/HTTP metrics to `shell-collector:4318` over `shell-phosphor`.
Select Prometheus job `phosphor`. The phosphor_machines gauge counts machines. Use bounded outcomes for connection events and keep machine identities out of labels.

Update the [dashboard](https://github.com/brporter/shared/tree/main/telemetry/grafana/dashboards/phosphor)
and collector attribute filters in shared when changing instruments or label names.
Keep existing series available until the dashboard switches over.

## Release

CI publishes image candidates to GHCR. Copy the digest from the successful
workflow summary into `phosphor.relay` in [shared/images.json](https://github.com/brporter/shared/blob/main/images.json).
Merge a separate PR there to deploy. Publishing a tag leaves production unchanged.
[Shared](https://github.com/brporter/shared) owns production Compose files, routes and rollback.
