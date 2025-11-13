package main

import (
	"context"
	"flag"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/mwennrich/gateway-listener-controller/internal/controller"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(gatewayv1.AddToScheme(scheme))
}

func main() {
	var metricsAddr string
	var probeAddr string
	var enableLeaderElection bool

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")

	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Metrics: metricsserver.Options{
			BindAddress: metricsAddr,
		},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "gateway-listener-controller.example.com",
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err = (&controller.HTTPRouteReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "HTTPRoute")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	// Perform initial update of all existing managed listeners
	go func() {
		setupLog.Info("waiting for manager to be ready before initial listener update")
		<-mgr.Elected()

		setupLog.Info("performing initial update of managed listeners on all gateways")
		ctx := context.Background()

		var gatewayList gatewayv1.GatewayList
		if err := mgr.GetClient().List(ctx, &gatewayList); err != nil {
			setupLog.Error(err, "failed to list Gateways for initial update")
			return
		}

		setupLog.Info("found Gateways for initial update", "count", len(gatewayList.Items))

		reconciler := &controller.HTTPRouteReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
		}

		for _, gateway := range gatewayList.Items {
			setupLog.Info("checking managed listeners on gateway",
				"namespace", gateway.Namespace,
				"name", gateway.Name)

			if reconciler.UpdateManagedListeners(&gateway) {
				err := mgr.GetClient().Update(ctx, &gateway)
				if err != nil {
					setupLog.Error(err, "failed to update Gateway during startup",
						"namespace", gateway.Namespace,
						"name", gateway.Name)
					continue
				}
				setupLog.Info("updated managed listeners on gateway",
					"namespace", gateway.Namespace,
					"name", gateway.Name)
			} else {
				setupLog.Info("no updates needed for gateway",
					"namespace", gateway.Namespace,
					"name", gateway.Name)
			}
		}

		setupLog.Info("initial listener update completed")
	}()

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
