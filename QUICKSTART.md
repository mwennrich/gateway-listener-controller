# Quickstart Guide

## Check Prerequisites

1. Kubernetes cluster is running:
```bash
kubectl cluster-info
```

2. Gateway API is installed:
```bash
kubectl get crd gateways.gateway.networking.k8s.io
```

If not installed:
```bash
kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.0.0/standard-install.yaml
```

## Test Controller Locally

1. Install dependencies:
```bash
go mod tidy
```

2. Run controller locally:
```bash
go run cmd/main.go
```

The controller connects to the cluster configured in `~/.kube/config`.

## Try the Example

1. In another terminal, create example resources:
```bash
kubectl apply -f config/samples/example.yaml
```

2. Check the Gateway (listeners should be automatically added):
```bash
kubectl get gateway example-gateway -o yaml
```

You should see six new listeners (HTTP and HTTPS for each hostname):
- `auto-http-example-com-<hash>` (port 80)
- `auto-https-example-com-<hash>` (port 443)
- `auto-http-www-example-com-<hash>` (port 80)
- `auto-https-www-example-com-<hash>` (port 443)
- `auto-http-api-example-com-<hash>` (port 80)
- `auto-https-api-example-com-<hash>` (port 443)

3. Watch the controller logs:
```bash
# In the terminal where the controller is running, you should see:
# "Adding new HTTP listener to gateway" for each hostname
# "Adding new HTTPS listener to gateway" for each hostname
```

## Deploy Controller to Cluster

1. Build Docker image:
```bash
make docker-build IMG=gateway-listener-controller:v1.0.0
```

2. Load image into cluster (for local development with kind/minikube):
```bash
# For kind:
kind load docker-image gateway-listener-controller:v1.0.0

# For minikube:
minikube image load gateway-listener-controller:v1.0.0
```

3. Adjust image name in deployment:
```bash
# In config/deployment.yaml, change the image line to:
# image: gateway-listener-controller:v1.0.0
```

4. Deploy:
```bash
kubectl apply -f config/deployment.yaml
```

5. Check status:
```bash
kubectl get pods -n gateway-listener-system
kubectl logs -n gateway-listener-system -l app=gateway-listener-controller
```

## Test Garbage Collection

1. Delete the HTTPRoutes:
```bash
kubectl delete httproute example-route-http example-route-https
```

2. Check the Gateway (listeners should have been removed):
```bash
kubectl get gateway example-gateway -o yaml
```

The auto-generated listeners should now be gone.

## Cleanup

```bash
# Delete example resources
kubectl delete -f config/samples/example.yaml

# Delete controller (if deployed)
kubectl delete -f config/deployment.yaml
```

## Troubleshooting

### "Gateway not found" error
- Ensure the Gateway exists before creating the HTTPRoute
- Check namespace and name in `spec.parentRefs`

### Listeners not being created
- Verify RBAC permissions
- Check controller logs for errors
- Ensure no matching listener already exists

### Controller won't start
- Check if Gateway API CRDs are installed
- Verify kubeconfig file
- Check logs with `kubectl logs`
