# Gateway Auto-Listener Controller

A Kubernetes controller that automatically adds listeners to Gateway resources when new HTTPRoutes are created.

## Overview

This controller watches HTTPRoute objects and ensures that for each new hostname defined in an HTTPRoute, a corresponding listener exists in the referenced Gateway object.

### Features

- ✅ Automatic addition of HTTP listeners (port 80) to Gateways
- ✅ Support for wildcard hostnames
- ✅ Garbage collection: Removes unused auto-generated listeners
- ✅ Unique listener names based on hostname hashes
- ✅ RBAC-compliant permissions

## Prerequisites

- Go 1.25+
- Kubernetes cluster with Gateway API v1 installed
- kubectl configured for cluster access
- Docker (for container builds)

## Installing the Gateway API

If the Gateway API is not yet installed in your cluster:

```bash
kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.0.0/standard-install.yaml
```

## Development

### Clone project and install dependencies

```bash
cd /home/iz00848/git/mwennrich/gateway-listener-controller
go mod tidy
```

### Run locally

Run the controller locally against a Kubernetes cluster:

```bash
make run
```

### Build

Build binary locally:

```bash
make build
```

This creates the binary in `bin/manager`.

### Build Docker image

```bash
make docker-build IMG=gateway-listener-controller:latest
```

## Deployment

### Deploy to cluster

```bash
# Build Docker image and push to registry
make docker-build IMG=<your-registry>/gateway-listener-controller:latest
make docker-push IMG=<your-registry>/gateway-listener-controller:latest

# Adjust deployment (change image in config/deployment.yaml)
# Then deploy:
make deploy
```

### Manual deployment

```bash
kubectl apply -f config/deployment.yaml
```

## Usage

### Example: Creating an HTTPRoute

First, create a Gateway:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: my-gateway
  namespace: default
spec:
  gatewayClassName: istio
  listeners: []
```

Then create an HTTPRoute:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: my-route
  namespace: default
spec:
  parentRefs:
  - name: my-gateway
  hostnames:
  - "example.com"
  - "www.example.com"
  rules:
  - backendRefs:
    - name: my-service
      port: 8080
```

The controller will automatically add listeners for `example.com` and `www.example.com` to the Gateway:

```bash
kubectl get gateway my-gateway -o yaml
```

You should see new listeners with names like `auto-http-example-com-<hash>`.

### Auto-generated Listeners

Auto-generated listeners have the following properties:

- **Name**: `auto-http-<sanitized-hostname>-<hash>`
- **Port**: 80
- **Protocol**: HTTP
- **AllowedRoutes**: HTTPRoute from the same namespace

### Garbage Collection

When an HTTPRoute is deleted and no other HTTPRoutes use the same hostname, the corresponding auto-generated listener is automatically removed from the Gateway.

## Architecture

### Components

- **HTTPRouteReconciler**: Main reconciliation loop
  - Watches HTTPRoute creation/updates/deletions
  - Adds missing listeners to referenced Gateways
  - Triggers garbage collection on deletions

### Reconciliation Logic

1. HTTPRoute is created/updated
2. Controller reads `spec.parentRefs` and identifies the target Gateway
3. For each hostname in `spec.hostnames`:
   - Checks if a matching listener already exists (exact or wildcard)
   - If not: Creates new HTTP listener
4. Updates the Gateway with new listeners

### Garbage Collection Logic

1. HTTPRoute is deleted
2. Controller collects all hostnames still used by existing HTTPRoutes
3. Iterates through all Gateways and removes auto-generated listeners that are no longer needed

## Configuration

### Annotations

The controller supports annotations to control which resources are managed:

#### HTTPRoute Annotations

- `gateway-auto-listener.example.com/enable`: Controls auto-listener management for individual HTTPRoutes
  - `"true"` (default): Enable auto-listener management
  - `"false"`: Disable auto-listener management for this route

Example:
```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: manual-route
  annotations:
    gateway-auto-listener.example.com/enable: "false"  # Disable auto-management
spec:
  # ... route spec
```

#### Gateway Annotations

- `gateway-auto-listener.example.com/auto-listener`: Controls whether the Gateway accepts auto-managed listeners
  - Not set or any value except `"disabled"` (default): Allow auto-listener management
  - `"disabled"`: Prevent this controller from modifying the Gateway

Example:
```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: manual-gateway
  annotations:
    gateway-auto-listener.example.com/auto-listener: "disabled"  # Protect from auto-management
spec:
  # ... gateway spec with manually managed listeners
```

### Use Cases for Annotations

1. **Different Gateway Classes**: Disable auto-management for Gateways using different implementations
2. **Manual Listener Configuration**: Protect specific Gateways that require custom listener configurations
3. **Gradual Migration**: Selectively enable/disable auto-management during migration
4. **Testing**: Easily test with and without auto-management by toggling annotations

### Environment Variables

- `--metrics-bind-address`: Address for metrics endpoint (default: `:8080`)
- `--health-probe-bind-address`: Address for health probe endpoint (default: `:8081`)
- `--leader-elect`: Enable leader election (default: `false`)

### RBAC Permissions

The controller requires the following permissions:

- **HTTPRoutes**: get, list, watch
- **Gateways**: get, list, watch, update, patch

## Tests

```bash
make test
```

## Monitoring

### Health Checks

- **Liveness**: `http://localhost:8081/healthz`
- **Readiness**: `http://localhost:8081/readyz`

### Metrics

Prometheus metrics are available at `http://localhost:8080/metrics`

## Troubleshooting

### Check logs

```bash
kubectl logs -n gateway-listener-system deployment/gateway-listener-controller
```

### Common Issues

1. **Gateway not updating**
   - Check if the controller has the correct RBAC permissions
   - Review logs for errors

2. **Listeners not being created**
   - Ensure `spec.parentRefs` correctly references an existing Gateway
   - Check if a matching listener (including wildcard) already exists

3. **HTTPRoute gets 404 / route_not_found**
   - Remove `sectionName` from `spec.parentRefs` in your HTTPRoute
   - The controller creates listeners with auto-generated names like `auto-http-<hostname>-<hash>`
   - Use `port` to match specific listeners (80 for HTTP, 443 for HTTPS)
   - Example:
     ```yaml
     spec:
       parentRefs:
       - name: my-gateway
         port: 443  # Matches HTTPS listener only
       # OR
       - name: my-gateway
         port: 80   # Matches HTTP listener only
     ```
   - Without `port`, the route matches ALL listeners with matching hostname

4. **Garbage collection not working**
   - Cleanup occurs when HTTPRoutes are deleted
   - Can be manually triggered by restarting the controller

## Development & Contributing

### Code Structure

```
.
├── cmd/
│   └── main.go                 # Main entry point
├── internal/
│   └── controller/
│       └── httproute_controller.go  # Controller logic
├── config/
│   └── deployment.yaml         # Kubernetes manifests
├── Dockerfile                  # Container image
├── Makefile                    # Build automation
└── go.mod                      # Go module definition
```

### Formatting & Linting

```bash
make fmt
make vet
```

## License

Apache 2.0

## Author

Michael Wennrich (@mwennrich)
