package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	// ManagedByAnnotation is the annotation key to mark auto-managed listeners
	ManagedByAnnotation = "gateway-auto-listener.example.com/managed-by"
	// ManagedByValue is the annotation value for auto-managed listeners
	ManagedByValue = "auto-listener-controller"
	// HTTPListenerPrefix is the prefix for auto-generated HTTP listener names
	HTTPListenerPrefix = "auto-http-"
	// HTTPSListenerPrefix is the prefix for auto-generated HTTPS listener names
	HTTPSListenerPrefix = "auto-https-"

	// EnableAutoListenerAnnotation is the annotation to enable auto-listener management on HTTPRoutes
	// Set to "true" to enable, "false" to disable. If not set, defaults to enabled.
	EnableAutoListenerAnnotation = "gateway-auto-listener.example.com/enable"

	// GatewayAutoListenerAnnotation is the annotation on Gateways to control auto-listener management
	// Set to "disabled" to prevent this controller from managing the Gateway
	GatewayAutoListenerAnnotation = "gateway-auto-listener.example.com/auto-listener"
)

// HTTPRouteReconciler reconciles a HTTPRoute object
type HTTPRouteReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes/status,verbs=get
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways/status,verbs=get

// Reconcile is the main reconciliation loop
func (r *HTTPRouteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Load the HTTPRoute
	var route gatewayv1.HTTPRoute
	if err := r.Get(ctx, req.NamespacedName, &route); err != nil {
		if errors.IsNotFound(err) {
			// HTTPRoute was deleted - trigger garbage collection
			logger.Info("HTTPRoute deleted, triggering garbage collection")
			return r.garbageCollectListeners(ctx)
		}
		logger.Error(err, "Unable to fetch HTTPRoute")
		return ctrl.Result{}, err
	}

	// Check if auto-listener management is enabled for this HTTPRoute
	if !r.isAutoListenerEnabled(&route) {
		logger.V(1).Info("Auto-listener management disabled for HTTPRoute, skipping",
			"namespace", route.Namespace,
			"name", route.Name)
		return ctrl.Result{}, nil
	}

	// Process each parent reference
	for _, parentRef := range route.Spec.ParentRefs {
		if err := r.reconcileParentGatewayWithRetry(ctx, &route, parentRef); err != nil {
			logger.Error(err, "Failed to reconcile parent gateway",
				"parentRef", parentRef.Name)
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
}

// reconcileParentGateway reconciles a single parent gateway reference
func (r *HTTPRouteReconciler) reconcileParentGateway(ctx context.Context, route *gatewayv1.HTTPRoute, parentRef gatewayv1.ParentReference) error {
	logger := log.FromContext(ctx)

	// Determine the gateway namespace (default to route's namespace if not specified)
	gwNamespace := route.Namespace
	if parentRef.Namespace != nil {
		gwNamespace = string(*parentRef.Namespace)
	}

	// Load the Gateway
	gwName := types.NamespacedName{
		Name:      string(parentRef.Name),
		Namespace: gwNamespace,
	}

	var gateway gatewayv1.Gateway
	if err := r.Get(ctx, gwName, &gateway); err != nil {
		if errors.IsNotFound(err) {
			logger.Error(err, "Gateway not found", "gateway", gwName)
			return fmt.Errorf("gateway %s not found", gwName)
		}
		return err
	}

	// Check if auto-listener management is enabled for this Gateway
	if !r.isGatewayAutoListenerEnabled(&gateway) {
		logger.V(1).Info("Auto-listener management disabled for Gateway, skipping",
			"gateway", gwName)
		return nil
	}

	// Check if we need to add any listeners or update existing ones
	modified := false
	for _, hostname := range route.Spec.Hostnames {
		if r.needsListener(&gateway, hostname, gatewayv1.HTTPProtocolType) {
			httpListener := r.createHTTPListener(hostname)
			gateway.Spec.Listeners = append(gateway.Spec.Listeners, httpListener)
			modified = true
			logger.Info("Adding new HTTP listener to gateway",
				"gateway", gwName,
				"hostname", hostname,
				"listener", httpListener.Name)
		}
		if r.needsListener(&gateway, hostname, gatewayv1.HTTPSProtocolType) {
			httpsListener := r.createHTTPSListener(hostname, route.Name)
			gateway.Spec.Listeners = append(gateway.Spec.Listeners, httpsListener)
			modified = true
			logger.Info("Adding new HTTPS listener to gateway",
				"gateway", gwName,
				"hostname", hostname,
				"listener", httpsListener.Name)
		}
	}

	// Update existing auto-managed listeners to use NamespacesFromAll
	if r.UpdateManagedListeners(&gateway) {
		modified = true
		logger.Info("Updated existing managed listeners to allow all namespaces", "gateway", gwName)
	}

	// Update the Gateway if modified
	if modified {
		if err := r.Update(ctx, &gateway); err != nil {
			// Don't log conflicts as errors since they will be retried
			if errors.IsConflict(err) {
				logger.V(1).Info("Conflict updating Gateway, will retry", "gateway", gwName)
			} else {
				logger.Error(err, "Failed to update Gateway", "gateway", gwName)
			}
			return err
		}
		logger.Info("Successfully updated Gateway with new listeners", "gateway", gwName)
	}

	return nil
}

// reconcileParentGatewayWithRetry wraps reconcileParentGateway with retry logic for conflicts
func (r *HTTPRouteReconciler) reconcileParentGatewayWithRetry(ctx context.Context, route *gatewayv1.HTTPRoute, parentRef gatewayv1.ParentReference) error {
	logger := log.FromContext(ctx)
	maxRetries := 5

	for i := 0; i < maxRetries; i++ {
		err := r.reconcileParentGateway(ctx, route, parentRef)
		if err == nil {
			if i > 0 {
				logger.Info("Successfully reconciled gateway after retry",
					"parentRef", parentRef.Name,
					"attempts", i+1)
			}
			return nil
		}

		// Check if it's a conflict error
		if errors.IsConflict(err) {
			if i < maxRetries-1 {
				logger.V(1).Info("Conflict detected, retrying...",
					"attempt", i+1,
					"maxRetries", maxRetries,
					"parentRef", parentRef.Name)
				continue
			} else {
				// Last attempt failed
				logger.Error(err, "Failed to reconcile gateway after all retries",
					"parentRef", parentRef.Name,
					"attempts", maxRetries)
			}
		}

		// Not a conflict error, or last retry failed, return immediately
		return err
	}

	return fmt.Errorf("failed to reconcile gateway after %d retries due to conflicts", maxRetries)
}

// needsListener checks if a listener for the given hostname and protocol already exists
func (r *HTTPRouteReconciler) needsListener(gateway *gatewayv1.Gateway, hostname gatewayv1.Hostname, protocol gatewayv1.ProtocolType) bool {
	hostnameStr := string(hostname)

	for _, listener := range gateway.Spec.Listeners {
		// Skip if protocol doesn't match
		if listener.Protocol != protocol {
			continue
		}

		if listener.Hostname == nil {
			continue
		}

		listenerHostname := string(*listener.Hostname)

		// Exact match
		if listenerHostname == hostnameStr {
			return false
		}

		// Wildcard match
		if strings.HasPrefix(listenerHostname, "*.") {
			wildcardDomain := strings.TrimPrefix(listenerHostname, "*.")
			if strings.HasSuffix(hostnameStr, "."+wildcardDomain) || hostnameStr == wildcardDomain {
				return false
			}
		}
	}

	return true
}

// createHTTPListener creates a new HTTP listener for the given hostname
func (r *HTTPRouteReconciler) createHTTPListener(hostname gatewayv1.Hostname) gatewayv1.Listener {
	listenerName := generateListenerName(HTTPListenerPrefix, hostname)
	hostnamePtr := new(gatewayv1.Hostname)
	*hostnamePtr = hostname

	return gatewayv1.Listener{
		Name:     gatewayv1.SectionName(listenerName),
		Hostname: hostnamePtr,
		Port:     80,
		Protocol: gatewayv1.HTTPProtocolType,
		AllowedRoutes: &gatewayv1.AllowedRoutes{
			Kinds: []gatewayv1.RouteGroupKind{
				{
					Kind: "HTTPRoute",
				},
			},
			Namespaces: &gatewayv1.RouteNamespaces{
				From: func() *gatewayv1.FromNamespaces {
					from := gatewayv1.NamespacesFromAll
					return &from
				}(),
			},
		},
	}
}

// createHTTPSListener creates a new HTTPS listener for the given hostname
func (r *HTTPRouteReconciler) createHTTPSListener(hostname gatewayv1.Hostname, routeName string) gatewayv1.Listener {
	listenerName := generateListenerName(HTTPSListenerPrefix, hostname)
	hostnamePtr := new(gatewayv1.Hostname)
	*hostnamePtr = hostname

	// Create secret name from route name
	secretName := gatewayv1.ObjectName(routeName + "-tls")
	kind := gatewayv1.Kind("Secret")

	return gatewayv1.Listener{
		Name:     gatewayv1.SectionName(listenerName),
		Hostname: hostnamePtr,
		Port:     443,
		Protocol: gatewayv1.HTTPSProtocolType,
		TLS: &gatewayv1.GatewayTLSConfig{
			Mode: func() *gatewayv1.TLSModeType {
				mode := gatewayv1.TLSModeTerminate
				return &mode
			}(),
			CertificateRefs: []gatewayv1.SecretObjectReference{
				{
					Kind: &kind,
					Name: secretName,
				},
			},
		},
		AllowedRoutes: &gatewayv1.AllowedRoutes{
			Kinds: []gatewayv1.RouteGroupKind{
				{
					Kind: "HTTPRoute",
				},
			},
			Namespaces: &gatewayv1.RouteNamespaces{
				From: func() *gatewayv1.FromNamespaces {
					from := gatewayv1.NamespacesFromAll
					return &from
				}(),
			},
		},
	}
}

// UpdateManagedListeners updates existing auto-managed listeners to ensure they match desired configuration
func (r *HTTPRouteReconciler) UpdateManagedListeners(gateway *gatewayv1.Gateway) bool {
	modified := false

	for i := range gateway.Spec.Listeners {
		listener := &gateway.Spec.Listeners[i]
		listenerName := string(listener.Name)

		// Check if this is a managed listener
		isHTTP := strings.HasPrefix(listenerName, HTTPListenerPrefix)
		isHTTPS := strings.HasPrefix(listenerName, HTTPSListenerPrefix)

		if !isHTTP && !isHTTPS {
			continue
		}

		// Determine expected configuration based on listener type
		var expectedPort gatewayv1.PortNumber
		var expectedProtocol gatewayv1.ProtocolType

		if isHTTP {
			expectedPort = 80
			expectedProtocol = gatewayv1.HTTPProtocolType
		} else {
			expectedPort = 443
			expectedProtocol = gatewayv1.HTTPSProtocolType
		}

		// Fix port if incorrect
		if listener.Port != expectedPort {
			listener.Port = expectedPort
			modified = true
		}

		// Fix protocol if incorrect
		if listener.Protocol != expectedProtocol {
			listener.Protocol = expectedProtocol
			modified = true
		}

		// Fix HTTPS listener without TLS config
		if isHTTPS && listener.TLS == nil {
			mode := gatewayv1.TLSModeTerminate
			kind := gatewayv1.Kind("Secret")
			listener.TLS = &gatewayv1.GatewayTLSConfig{
				Mode: &mode,
				CertificateRefs: []gatewayv1.SecretObjectReference{
					{
						Kind: &kind,
						Name: gatewayv1.ObjectName("unknown-tls"), // Placeholder, should be fixed by route reconciliation
					},
				},
			}
			modified = true
		}

		// Fix HTTP listener with TLS config
		if isHTTP && listener.TLS != nil {
			listener.TLS = nil
			modified = true
		}

		// Ensure AllowedRoutes exists
		if listener.AllowedRoutes == nil {
			listener.AllowedRoutes = &gatewayv1.AllowedRoutes{}
			modified = true
		}

		// Ensure Kinds are correct
		expectedKinds := []gatewayv1.RouteGroupKind{
			{
				Kind: "HTTPRoute",
			},
		}
		if !routeKindsEqual(listener.AllowedRoutes.Kinds, expectedKinds) {
			listener.AllowedRoutes.Kinds = expectedKinds
			modified = true
		}

		// Ensure Namespaces are correct
		if listener.AllowedRoutes.Namespaces == nil {
			listener.AllowedRoutes.Namespaces = &gatewayv1.RouteNamespaces{}
			modified = true
		}

		// Ensure NamespacesFromAll is set
		if listener.AllowedRoutes.Namespaces.From == nil ||
			*listener.AllowedRoutes.Namespaces.From != gatewayv1.NamespacesFromAll {
			from := gatewayv1.NamespacesFromAll
			listener.AllowedRoutes.Namespaces.From = &from
			modified = true
		}
	}

	return modified
}

// routeKindsEqual checks if two RouteGroupKind slices are equal
func routeKindsEqual(a, b []gatewayv1.RouteGroupKind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind != b[i].Kind {
			return false
		}
		// Group is optional, only compare if both are set
		if a[i].Group != nil && b[i].Group != nil && *a[i].Group != *b[i].Group {
			return false
		}
	}
	return true
}

// generateListenerName creates a unique listener name from a prefix and hostname
func generateListenerName(prefix string, hostname gatewayv1.Hostname) string {
	// Sanitize hostname for use in listener name
	sanitized := strings.ReplaceAll(string(hostname), ".", "-")
	sanitized = strings.ReplaceAll(sanitized, "*", "wildcard")

	// Create hash to ensure uniqueness and reasonable length
	hash := sha256.Sum256([]byte(hostname))
	hashStr := fmt.Sprintf("%x", hash[:4])

	return fmt.Sprintf("%s%s-%s", prefix, sanitized, hashStr)
}

// garbageCollectListeners removes listeners that are no longer needed
func (r *HTTPRouteReconciler) garbageCollectListeners(ctx context.Context) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// List all HTTPRoutes
	var routeList gatewayv1.HTTPRouteList
	if err := r.List(ctx, &routeList); err != nil {
		logger.Error(err, "Failed to list HTTPRoutes for garbage collection")
		return ctrl.Result{}, err
	}

	// Build a map of all hostnames still in use
	hostnamesInUse := make(map[string]map[string]bool) // gateway -> hostname -> true

	for _, route := range routeList.Items {
		for _, parentRef := range route.Spec.ParentRefs {
			gwNamespace := route.Namespace
			if parentRef.Namespace != nil {
				gwNamespace = string(*parentRef.Namespace)
			}
			gwKey := fmt.Sprintf("%s/%s", gwNamespace, parentRef.Name)

			if hostnamesInUse[gwKey] == nil {
				hostnamesInUse[gwKey] = make(map[string]bool)
			}

			for _, hostname := range route.Spec.Hostnames {
				hostnamesInUse[gwKey][string(hostname)] = true
			}
		}
	}

	// List all Gateways
	var gatewayList gatewayv1.GatewayList
	if err := r.List(ctx, &gatewayList); err != nil {
		logger.Error(err, "Failed to list Gateways for garbage collection")
		return ctrl.Result{}, err
	}

	// Clean up listeners in each Gateway
	for _, gateway := range gatewayList.Items {
		gwKey := fmt.Sprintf("%s/%s", gateway.Namespace, gateway.Name)
		modified := false
		newListeners := []gatewayv1.Listener{}

		for _, listener := range gateway.Spec.Listeners {
			// Check if this listener is managed by us
			isManaged := false
			listenerName := string(listener.Name)
			if strings.HasPrefix(listenerName, HTTPListenerPrefix) || strings.HasPrefix(listenerName, HTTPSListenerPrefix) {
				isManaged = true
			}

			// If not managed, keep it
			if !isManaged {
				newListeners = append(newListeners, listener)
				continue
			}

			// If managed, check if hostname is still in use
			if listener.Hostname != nil {
				hostname := string(*listener.Hostname)
				if hostnamesInUse[gwKey] != nil && hostnamesInUse[gwKey][hostname] {
					newListeners = append(newListeners, listener)
					continue
				}
			}

			// Listener is managed but no longer needed
			logger.Info("Removing unused listener",
				"gateway", gwKey,
				"listener", listener.Name,
				"hostname", listener.Hostname)
			modified = true
		}

		// Update the Gateway if modified
		if modified {
			gateway.Spec.Listeners = newListeners

			// Retry on conflict
			maxRetries := 5
			for i := 0; i < maxRetries; i++ {
				err := r.Update(ctx, &gateway)
				if err == nil {
					logger.Info("Successfully cleaned up Gateway listeners", "gateway", gwKey)
					break
				}

				if errors.IsConflict(err) && i < maxRetries-1 {
					logger.Info("Conflict during garbage collection, retrying...",
						"gateway", gwKey,
						"attempt", i+1,
						"maxRetries", maxRetries)

					// Re-fetch the gateway to get the latest version
					var freshGateway gatewayv1.Gateway
					gwName := types.NamespacedName{
						Name:      gateway.Name,
						Namespace: gateway.Namespace,
					}
					if err := r.Get(ctx, gwName, &freshGateway); err != nil {
						logger.Error(err, "Failed to re-fetch Gateway during retry", "gateway", gwKey)
						return ctrl.Result{}, err
					}

					// Re-apply the listener cleanup
					newListeners = []gatewayv1.Listener{}
					for _, listener := range freshGateway.Spec.Listeners {
						isManaged := false
						listenerName := string(listener.Name)
						if strings.HasPrefix(listenerName, HTTPListenerPrefix) || strings.HasPrefix(listenerName, HTTPSListenerPrefix) {
							isManaged = true
						}

						if !isManaged {
							newListeners = append(newListeners, listener)
							continue
						}

						if listener.Hostname != nil {
							hostname := string(*listener.Hostname)
							if hostnamesInUse[gwKey] != nil && hostnamesInUse[gwKey][hostname] {
								newListeners = append(newListeners, listener)
								continue
							}
						}
					}

					freshGateway.Spec.Listeners = newListeners
					gateway = freshGateway
					continue
				}

				logger.Error(err, "Failed to update Gateway during garbage collection", "gateway", gwKey)
				return ctrl.Result{}, err
			}
		}
	}

	return ctrl.Result{}, nil
}

// isAutoListenerEnabled checks if auto-listener management is enabled for the given HTTPRoute
func (r *HTTPRouteReconciler) isAutoListenerEnabled(route *gatewayv1.HTTPRoute) bool {
	if route.Annotations == nil {
		return true // Default: enabled
	}

	value, exists := route.Annotations[EnableAutoListenerAnnotation]
	if !exists {
		return true // Default: enabled
	}

	// Only disable if explicitly set to "false"
	return value != "false"
}

// isGatewayAutoListenerEnabled checks if auto-listener management is enabled for the given Gateway
func (r *HTTPRouteReconciler) isGatewayAutoListenerEnabled(gateway *gatewayv1.Gateway) bool {
	if gateway.Annotations == nil {
		return true // Default: enabled
	}

	value, exists := gateway.Annotations[GatewayAutoListenerAnnotation]
	if !exists {
		return true // Default: enabled
	}

	// Disable if set to "disabled"
	return value != "disabled"
}

// SetupWithManager sets up the controller with the Manager
func (r *HTTPRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1.HTTPRoute{}).
		Complete(r)
}
