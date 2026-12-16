// Package metrics holds Altinnator's own Prometheus metrics. They are served next to controller-runtime's on the
// manager's metrics endpoint.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Values of the result label of Withdrawals
const (
	WithdrawalWithdrawn = "withdrawn"
	WithdrawalNothing   = "nothing_to_withdraw"
	WithdrawalRetained  = "retained"
	WithdrawalRejected  = "rejected"
	WithdrawalFailed    = "failed"
)

// Values of the field label of Drift that are not fields of the spec
const (
	DriftFieldResource = "resource"
	DriftFieldStatus   = "status"
	DriftFieldPolicy   = "policy"
)

const labelKind = "kind"

var (
	Syncs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "altinnator_syncs_total",
		Help: "Syncs with Altinn, by the reason of the Ready condition they ended with.",
	}, []string{labelKind, "result"})

	Drift = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "altinnator_drift_total",
		Help: "Fields found changed in Altinn since the last successful sync of the same spec, by field.",
	}, []string{labelKind, "field"})

	Withdrawals = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "altinnator_withdrawals_total",
		Help: "Deletions of a custom resource with a finalizer, by what happened to the resource in Altinn.",
	}, []string{labelKind, "result"})
)

func init() {
	ctrlmetrics.Registry.MustRegister(Syncs, Drift, Withdrawals)
}
