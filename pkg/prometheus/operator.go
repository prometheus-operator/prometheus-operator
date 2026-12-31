// Copyright The prometheus-operator Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package prometheus

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/common/model"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
	"github.com/prometheus-operator/prometheus-operator/pkg/prometheus/validation"
)

// Config defines the operator's parameters for the Prometheus controllers.
// Whenever the value of one of these parameters is changed, it triggers an
// update of the managed statefulsets.
type Config struct {
	LocalHost                      string
	ReloaderConfig                 operator.ContainerConfig
	PrometheusDefaultBaseImage     string
	ThanosDefaultBaseImage         string
	Annotations                    operator.Map
	Labels                         operator.Map
	WatchObjectRefsInAllNamespaces bool
}

// StatefulSetGetter returns a statefulset object identified by
// <namespace>/<name>.
type StatefulSetGetter interface {
	Get(string) (runtime.Object, error)
}

// ReconciledConditionGetter returns the Reconciled condition for the
// workload resource identified by <namespace>/<name>. The second argument is
// the observed generation.
type ReconciledConditionGetter interface {
	GetCondition(string, int64) monitoringv1.Condition
}

// DeletionChecker returns true if the given object is being deleted.
type DeletionChecker interface {
	DeletionInProgress(o metav1.Object) bool
}

// StatusReporter reports the status for Prometheus and PrometheusAgent
// resources based on the state of the statefulsets and pods.
type StatusReporter struct {
	client       kubernetes.Interface
	rcg          ReconciledConditionGetter
	ssg          StatefulSetGetter
	dc           DeletionChecker
	repairPolicy operator.RepairPolicy
}

// NewStatusReporter returns a new StatusReporter.
func NewStatusReporter(client kubernetes.Interface, rcg ReconciledConditionGetter, ssg StatefulSetGetter, dc DeletionChecker, repairPolicy operator.RepairPolicy) *StatusReporter {
	return &StatusReporter{
		client:       client,
		rcg:          rcg,
		ssg:          ssg,
		dc:           dc,
		repairPolicy: repairPolicy,
	}
}

func KeyToStatefulSetKey(p monitoringv1.PrometheusInterface, key string, shard int) string {
	keyParts := strings.Split(key, "/")
	return fmt.Sprintf("%s/%s", keyParts[0], statefulSetNameFromPrometheusName(p, keyParts[1], shard))
}

func statefulSetNameFromPrometheusName(p monitoringv1.PrometheusInterface, name string, shard int) string {
	if shard == 0 {
		return fmt.Sprintf("%s-%s", Prefix(p), name)
	}
	return fmt.Sprintf("%s-%s-shard-%d", Prefix(p), name, shard)
}

func NewTLSAssetSecret(p monitoringv1.PrometheusInterface, config Config) *corev1.Secret {
	s := &corev1.Secret{
		Data: map[string][]byte{},
	}

	operator.UpdateObject(
		s,
		operator.WithLabels(config.Labels),
		operator.WithAnnotations(config.Annotations),
		operator.WithManagingOwner(p),
		operator.WithName(TLSAssetsSecretName(p)),
		operator.WithNamespace(p.GetObjectMeta().GetNamespace()),
	)

	return s
}

// validateRemoteWriteSpec checks that mutually exclusive configurations are not
// included in the Prometheus remoteWrite configuration section, while also validating
// the RemoteWriteSpec child fields.
// Reference:
// https://github.com/prometheus/prometheus/blob/main/docs/configuration/configuration.md#remote_write
func (cg *ConfigGenerator) validateRemoteWriteSpec(spec monitoringv1.RemoteWriteSpec) error {
	var nonNilFields []string
	for k, v := range map[string]any{
		"basicAuth":     spec.BasicAuth,
		"oauth2":        spec.OAuth2,
		"authorization": spec.Authorization,
		"sigv4":         spec.Sigv4,
		"azureAd":       spec.AzureAD,
		"googleIAM":     spec.GoogleIAM,
	} {
		if reflect.ValueOf(v).IsNil() {
			continue
		}

		nonNilFields = append(nonNilFields, fmt.Sprintf("%q", k))
	}

	if len(nonNilFields) > 1 {
		return fmt.Errorf("%s can't be set at the same time, at most one of them must be defined", strings.Join(nonNilFields, " and "))
	}

	if spec.AzureAD != nil {
		if spec.AzureAD.ManagedIdentity == nil && spec.AzureAD.OAuth == nil && spec.AzureAD.SDK == nil && spec.AzureAD.WorkloadIdentity == nil {
			return fmt.Errorf("must provide Azure Managed Identity, Azure OAuth, Azure SDK, or Azure Workload Identity in the Azure AD config")
		}

		if spec.AzureAD.ManagedIdentity != nil && spec.AzureAD.OAuth != nil {
			return fmt.Errorf("cannot provide both Azure Managed Identity and Azure OAuth in the Azure AD config")
		}

		if spec.AzureAD.OAuth != nil && spec.AzureAD.SDK != nil {
			return fmt.Errorf("cannot provide both Azure OAuth and Azure SDK in the Azure AD config")
		}

		if spec.AzureAD.ManagedIdentity != nil && spec.AzureAD.SDK != nil {
			return fmt.Errorf("cannot provide both Azure Managed Identity and Azure SDK in the Azure AD config")
		}

		if spec.AzureAD.ManagedIdentity != nil && spec.AzureAD.WorkloadIdentity != nil {
			return fmt.Errorf("cannot provide both Azure Managed Identity and Azure Workload Identity in the Azure AD config")
		}

		if spec.AzureAD.OAuth != nil && spec.AzureAD.WorkloadIdentity != nil {
			return fmt.Errorf("cannot provide both Azure OAuth and Azure Workload Identity in the Azure AD config")
		}

		if spec.AzureAD.SDK != nil && spec.AzureAD.WorkloadIdentity != nil {
			return fmt.Errorf("cannot provide both Azure SDK and Azure Workload Identity in the Azure AD config")
		}

		if spec.AzureAD.ManagedIdentity != nil {
			if err := cg.checkAzureADManagedIdentity(spec.AzureAD.ManagedIdentity); err != nil {
				return err
			}
		}

		if spec.AzureAD.OAuth != nil {
			if !cg.WithMinimumVersion("2.48.0").IsCompatible() {
				return fmt.Errorf("azureAD.oauth requires Prometheus >= v2.48.0")
			}
			_, err := uuid.Parse(spec.AzureAD.OAuth.ClientID)
			if err != nil {
				return fmt.Errorf("the provided Azure OAuth clientId is invalid")
			}
		}

		if spec.AzureAD.SDK != nil {
			if !cg.WithMinimumVersion("2.52.0").IsCompatible() {
				return fmt.Errorf("azureAD.sdk requires Prometheus >= v2.52.0")
			}
		}

		if spec.AzureAD.WorkloadIdentity != nil {
			if !cg.WithMinimumVersion("3.7.0").IsCompatible() {
				return fmt.Errorf("azureAD.workloadIdentity requires Prometheus >= v3.7.0")
			}
			_, err := uuid.Parse(spec.AzureAD.WorkloadIdentity.ClientID)
			if err != nil {
				return fmt.Errorf("the provided Azure Workload Identity clientId is invalid")
			}
			_, err = uuid.Parse(spec.AzureAD.WorkloadIdentity.TenantID)
			if err != nil {
				return fmt.Errorf("the provided Azure Workload Identity tenantId is invalid")
			}
		}
	}

	if spec.GoogleIAM != nil && !cg.WithMinimumVersion(GoogleIAMMinVersion).IsCompatible() {
		return fmt.Errorf("googleIAM requires Prometheus >= v%s", GoogleIAMMinVersion)
	}

	lcv, err := validation.NewLabelConfigValidatorFromVersion(cg.version)
	if err != nil {
		return fmt.Errorf("failed to create the relabel configuration validator: %w", err)
	}

	if err := lcv.Validate(spec.WriteRelabelConfigs); err != nil {
		return fmt.Errorf("invalid writeRelabelConfigs: %w", err)
	}

	if err := validateRemoteHeaders(spec.Headers); err != nil {
		return err
	}

	if err := validateRemoteTimeout(spec.RemoteTimeout); err != nil {
		return err
	}

	if err := validateQueueConfig(spec.QueueConfig); err != nil {
		return fmt.Errorf("queueConfig: %w", err)
	}

	if err := validateMetadataConfig(spec); err != nil {
		return fmt.Errorf("metadataConfig: %w", err)
	}

	return spec.Validate()
}

// reservedRemoteHeaders is the list of HTTP headers which can't be set in the
// remote write and remote read configurations.
// Reference:
// https://github.com/prometheus/prometheus/blob/v3.15.1/config/config.go#L49-L70
var reservedRemoteHeaders = sets.New(
	"host",
	"content-encoding",
	"content-length",
	"content-type",
	"user-agent",
	"connection",
	"keep-alive",
	"proxy-authenticate",
	"proxy-authorization",
	"www-authenticate",
	"accept-encoding",
	"x-prometheus-remote-write-version",
	"x-prometheus-remote-read-version",
	// Added by SigV4.
	"x-amz-date",
	"x-amz-security-token",
	"x-amz-content-sha256",
)

// validateRemoteHeaders returns an error if the headers of a remote write or
// remote read configuration contain a header that Prometheus doesn't allow.
// Prometheus refuses to load a configuration with such headers.
func validateRemoteHeaders(headers map[string]string) error {
	for _, header := range slices.Sorted(maps.Keys(headers)) {
		h := strings.ToLower(header)

		if h == "authorization" {
			return fmt.Errorf("headers: %q can't be set, use the basicAuth, authorization, oauth2, sigv4, azureAd or googleIAM fields instead", header)
		}

		if reservedRemoteHeaders.Has(h) {
			return fmt.Errorf("headers: %q is a reserved header and can't be set", header)
		}
	}

	return nil
}

// validateRemoteTimeout returns an error if the timeout of a remote write or
// remote read configuration isn't greater than zero. Every request would fail
// with such a timeout.
func validateRemoteTimeout(timeout *monitoringv1.NonEmptyDuration) error {
	if timeout == nil {
		return nil
	}

	d, err := model.ParseDuration(string(*timeout))
	if err != nil {
		return fmt.Errorf("invalid remoteTimeout: %w", err)
	}

	if d <= 0 {
		return fmt.Errorf("remoteTimeout (%s) must be greater than 0", *timeout)
	}

	return nil
}

// validateQueueConfig returns an error if batchSendDeadline isn't greater than
// zero or if maxBackoff is less than minBackoff. These fields need to be
// validated with the Prometheus parser to avoid errors when starting
// Prometheus or reloading the configuration.
func validateQueueConfig(qc *monitoringv1.QueueConfig) error {
	if qc == nil {
		return nil
	}

	if qc.BatchSendDeadline != nil {
		batchSendDeadline, err := model.ParseDuration(string(*qc.BatchSendDeadline))
		if err != nil {
			return fmt.Errorf("invalid batchSendDeadline: %w", err)
		}

		if batchSendDeadline <= 0 {
			return fmt.Errorf("batchSendDeadline (%s) must be greater than 0", *qc.BatchSendDeadline)
		}
	}

	if qc.MinBackoff == nil && qc.MaxBackoff == nil {
		return nil
	}

	minBackoff := ptr.Deref(qc.MinBackoff, defaultQueueMinBackoff)
	maxBackoff := ptr.Deref(qc.MaxBackoff, defaultQueueMaxBackoff)

	minDuration, err := model.ParseDuration(string(minBackoff))
	if err != nil {
		return fmt.Errorf("invalid minBackoff: %w", err)
	}

	maxDuration, err := model.ParseDuration(string(maxBackoff))
	if err != nil {
		return fmt.Errorf("invalid maxBackoff: %w", err)
	}

	// The values contradict each other. Prometheus rejects them since v3.12.0.
	if maxDuration < minDuration {
		return fmt.Errorf(
			"maxBackoff (%s) must not be less than minBackoff (%s)",
			describeBackoff(qc.MaxBackoff, maxBackoff),
			describeBackoff(qc.MinBackoff, minBackoff),
		)
	}

	return nil
}

// describeBackoff returns the value to print in an error message, telling
// whether it's the default value.
func describeBackoff(set *monitoringv1.Duration, value monitoringv1.Duration) string {
	if set == nil {
		return "default " + string(value)
	}

	return string(value)
}

// validateMetadataConfig returns an error if sendInterval isn't greater than
// zero when the metadata is sent with Remote Write 1.0. This field isn't
// validated by the CRD because CEL can't parse durations within the cost
// budget.
func validateMetadataConfig(spec monitoringv1.RemoteWriteSpec) error {
	mc := spec.MetadataConfig
	if mc == nil || !mc.Send || ptr.Deref(spec.MessageVersion, "") == monitoringv1.RemoteWriteMessageVersion2_0 {
		return nil
	}

	// The operator doesn't write an empty interval.
	if mc.SendInterval == "" {
		return nil
	}

	sendInterval, err := model.ParseDuration(string(mc.SendInterval))
	if err != nil {
		return fmt.Errorf("invalid sendInterval: %w", err)
	}

	if sendInterval <= 0 {
		return fmt.Errorf("sendInterval (%s) must be greater than 0", mc.SendInterval)
	}

	return nil
}

func (cg *ConfigGenerator) checkAzureADManagedIdentity(mid *monitoringv1.ManagedIdentity) error {
	// Prometheus >= v3.5.0 allows empty clientID values.
	if cg.WithMinimumVersion("3.5.0").IsCompatible() {
		return nil
	}

	if ptr.Deref(mid.ClientID, "") == "" {
		return fmt.Errorf("managedIdentidy: clientId is required with Prometheus < 3.5.0, current = %s", cg.version.String())
	}

	return nil
}

func combinedStatus(statuses []monitoringv1.ConditionStatus) monitoringv1.ConditionStatus {
	var status monitoringv1.ConditionStatus
	for _, s := range statuses {
		switch s {
		case monitoringv1.ConditionFalse:
			return monitoringv1.ConditionFalse
		case monitoringv1.ConditionDegraded:
			status = monitoringv1.ConditionDegraded
		case monitoringv1.ConditionUnknown:
			if status == "" {
				status = monitoringv1.ConditionUnknown
			}
		}
	}

	if status == "" {
		return monitoringv1.ConditionTrue
	}

	return status
}

func combinedReason(reasons []string) string {
	uniqReasons := sets.New[string]()
	for _, r := range reasons {
		if r != "" {
			uniqReasons.Insert(r)
		}
	}

	return strings.Join(sets.List(uniqReasons), "And")
}

// Process will determine the Status of a Prometheus or PrometheusAgent
// resource depending on the current state of the underlying workload resources
// (including pods).
func (sr *StatusReporter) Process(ctx context.Context, logger *slog.Logger, p monitoringv1.PrometheusInterface, key string) (*monitoringv1.PrometheusStatus, error) {
	commonFields := p.GetCommonPrometheusFields()
	pStatus := monitoringv1.PrometheusStatus{
		Paused: commonFields.Paused,
	}

	var (
		statuses []monitoringv1.ConditionStatus
		reasons  []string
		messages []string
		replicas = 1
	)

	if commonFields.Replicas != nil {
		replicas = int(*commonFields.Replicas)
	}

	for shard := range ExpectedStatefulSetShardNames(p) {
		ssetName := KeyToStatefulSetKey(p, key, shard)

		obj, err := sr.ssg.Get(ssetName)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// Statefulset hasn't been created or is already deleted.
				statuses, reasons = append(statuses, monitoringv1.ConditionFalse), append(reasons, "StatefulSetNotFound")
				messages = append(messages, fmt.Sprintf("shard %d: statefulset %s not found", shard, ssetName))
				pStatus.ShardStatuses = append(
					pStatus.ShardStatuses,
					monitoringv1.ShardStatus{
						ShardID: strconv.Itoa(shard),
					})

				continue
			}

			return nil, fmt.Errorf("failed to retrieve statefulset: %w", err)
		}

		sset := obj.(*appsv1.StatefulSet).DeepCopy()
		if sr.dc.DeletionInProgress(sset) {
			// The statefulset is going away (it may still belong to a previous
			// object with the same name), so it can't make this shard available.
			statuses, reasons = append(statuses, monitoringv1.ConditionFalse), append(reasons, "StatefulSetDeletionInProgress")
			messages = append(messages, fmt.Sprintf("shard %d: statefulset %s is being deleted", shard, ssetName))
			pStatus.ShardStatuses = append(
				pStatus.ShardStatuses,
				monitoringv1.ShardStatus{
					ShardID: strconv.Itoa(shard),
				})

			continue
		}

		stsReporter, err := operator.NewStatefulSetReporter(ctx, sr.client, sset)
		if err != nil {
			return nil, fmt.Errorf("failed to retrieve statefulset state: %w", err)
		}

		pStatus.Replicas += int32(len(stsReporter.Pods))
		pStatus.UpdatedReplicas += int32(len(stsReporter.UpdatedPods()))
		pStatus.AvailableReplicas += int32(len(stsReporter.ReadyPods()))
		pStatus.UnavailableReplicas += int32(len(stsReporter.Pods) - len(stsReporter.ReadyPods()))

		pStatus.ShardStatuses = append(
			pStatus.ShardStatuses,
			monitoringv1.ShardStatus{
				ShardID:             strconv.Itoa(shard),
				Replicas:            int32(len(stsReporter.Pods)),
				UpdatedReplicas:     int32(len(stsReporter.UpdatedPods())),
				AvailableReplicas:   int32(len(stsReporter.ReadyPods())),
				UnavailableReplicas: int32(len(stsReporter.Pods) - len(stsReporter.ReadyPods())),
			},
		)

		status, reason := stsReporter.StatusAndReasonForAvailableCondition(replicas)
		statuses, reasons = append(statuses, status), append(reasons, reason)
		if status == monitoringv1.ConditionTrue {
			continue
		}

		for _, p := range stsReporter.Pods {
			if m := p.Message(); m != "" {
				messages = append(messages, fmt.Sprintf("shard %d: pod %s: %s", shard, p.Name, m))
			}
		}

		if err := stsReporter.Repair(ctx, logger, sr.repairPolicy); err != nil {
			logger.Warn("failed to repair statefulset", "err", err)
		}
	}

	pStatus.Conditions = operator.UpdateConditions(
		p.GetStatus().Conditions,
		monitoringv1.Condition{
			Type:    monitoringv1.Available,
			Status:  combinedStatus(statuses),
			Reason:  combinedReason(reasons),
			Message: strings.Join(messages, "\n"),
			LastTransitionTime: metav1.Time{
				Time: time.Now().UTC(),
			},
			ObservedGeneration: p.GetObjectMeta().GetGeneration(),
		},
		sr.rcg.GetCondition(key, p.GetObjectMeta().GetGeneration()),
	)

	return &pStatus, nil
}
