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

package operator

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	// ConfigReloaderContainerName is the name of the config-reloader
	// container.
	ConfigReloaderContainerName = "config-reloader"

	// InitConfigReloaderContainerName is the name of the config-reloader init
	// container.
	InitConfigReloaderContainerName = "init-config-reloader"

	configReloaderPort     = 8080
	initConfigReloaderPort = 8081

	// ShardEnvVar is the name of the environment variable injected into the
	// config-reloader container that contains the shard number.
	ShardEnvVar = "SHARD"

	// PodNameEnvVar is the name of the environment variable injected in the
	// config-reloader container that contains the pod name.
	PodNameEnvVar = "POD_NAME"

	// NodeNameEnvVar is the name of the environment variable injected in the
	// config-reloader container that contains the node name.
	NodeNameEnvVar = "NODE_NAME"

	// TopologyZoneEnvVar is the name of the environment variable injected into
	// the config-reloader container that contains the topology zone assigned to
	// the shard.
	TopologyZoneEnvVar = "TOPOLOGY_ZONE"

	// InzoneShardEnvVar is the name of the environment variable injected into
	// the config-reloader container that contains the in-zone shard position
	// (floor(shardIndex / numZones)) when topology sharding is active.
	InzoneShardEnvVar = "INZONE_SHARD"
)

// ConfigReloader contains the options to configure
// a config-reloader container.
type ConfigReloader struct {
	name               string
	config             ContainerConfig
	webConfigFile      string
	configFile         string
	configEnvsubstFile string
	imagePullPolicy    corev1.PullPolicy
	listenLocal        bool
	localHost          string
	logFormat          string
	logLevel           string
	reloadURL          url.URL
	runtimeInfoURL     url.URL
	initContainer      bool
	shard              *int32
	zone               string
	inzoneShard        *int32
	volumeMounts       []corev1.VolumeMount
	watchedDirectories []string
	useSignal          bool
	withNodeNameEnv    bool
	containers         []corev1.Container
}

type ReloaderOption = func(*ConfigReloader)

func ReloaderUseSignal() ReloaderOption {
	return func(c *ConfigReloader) {
		c.useSignal = true
	}
}

// InitContainer runs the config-reloader program as an init container meaning
// that it exits right after generating the configuration.
func InitContainer() ReloaderOption {
	return func(c *ConfigReloader) {
		c.initContainer = true
	}
}

// WatchedDirectories sets the watchedDirectories option for the config-reloader container.
func WatchedDirectories(watchedDirectories []string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.watchedDirectories = watchedDirectories
	}
}

// WebConfigFile sets the webConfigFile option for the config-reloader container.
func WebConfigFile(config string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.webConfigFile = config
	}
}

// ConfigFile sets the configFile option for the config-reloader container.
func ConfigFile(configFile string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.configFile = configFile
	}
}

// ConfigEnvsubstFile sets the configEnvsubstFile option for the config-reloader container.
func ConfigEnvsubstFile(configEnvsubstFile string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.configEnvsubstFile = configEnvsubstFile
	}
}

// ReloaderConfig sets the config option for the config-reloader container.
func ReloaderConfig(rc ContainerConfig) ReloaderOption {
	return func(c *ConfigReloader) {
		c.config = rc
	}
}

// ReloaderURL sets the reloaderURL option for the config-reloader container.
func ReloaderURL(u url.URL) ReloaderOption {
	return func(c *ConfigReloader) {
		c.reloadURL = u
	}
}

// RuntimeInfoURL sets the runtimeInfoURL option for the config-reloader container.
func RuntimeInfoURL(u url.URL) ReloaderOption {
	return func(c *ConfigReloader) {
		c.runtimeInfoURL = u
	}
}

// ListenLocal sets the listenLocal option for the config-reloader container.
func ListenLocal(listenLocal bool) ReloaderOption {
	return func(c *ConfigReloader) {
		c.listenLocal = listenLocal
	}
}

// LocalHost sets the localHost option for the config-reloader container.
func LocalHost(localHost string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.localHost = localHost
	}
}

// LogFormat sets the logFormat option for the config-reloader container.
func LogFormat(logFormat string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.logFormat = logFormat
	}
}

// LogLevel sets the logLevel option for the config-reloader container.
func LogLevel(logLevel string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.logLevel = logLevel
	}
}

// VolumeMounts sets the volumeMounts option for the config-reloader container.
func VolumeMounts(mounts []corev1.VolumeMount) ReloaderOption {
	return func(c *ConfigReloader) {
		c.volumeMounts = mounts
	}
}

// Shard sets the shard option for the config-reloader container.
func Shard(shard int32) ReloaderOption {
	return func(c *ConfigReloader) {
		c.shard = &shard
	}
}

// ImagePullPolicy sets the imagePullPolicy option for the config-reloader container.
func ImagePullPolicy(imagePullPolicy corev1.PullPolicy) ReloaderOption {
	return func(c *ConfigReloader) {
		c.imagePullPolicy = imagePullPolicy
	}
}

// WithDaemonSetMode sets the options that work for DaemonSet mode.
// Currently we set SHARD env equal to 0, even though DaemonSet doesn't use this env.
// TODO: Remove SHARD env for DaemonSet mode.
func WithDaemonSetMode() ReloaderOption {
	return func(c *ConfigReloader) {
		c.withNodeNameEnv = true
		c.shard = new(int32(0))
	}
}

// Zone sets the topology zone for the config-reloader container.
// When set to a non-empty value, a TOPOLOGY_ZONE environment variable with the
// zone value is injected into the container.
func Zone(zone string) ReloaderOption {
	return func(c *ConfigReloader) {
		c.zone = zone
	}
}

// InzoneShard sets the in-zone shard position for the config-reloader container.
// When set to a non-nil value, an INZONE_SHARD environment variable is
// injected into the container.
// It should only be called when topology sharding is active.
func InzoneShard(isp *int32) ReloaderOption {
	return func(c *ConfigReloader) {
		c.inzoneShard = isp
	}
}

// EnvVarNamesFromContainer allows the config-reloader to use the environment
// variables defined in the container from the list which has the same name as
// the config-reloader container (e.g. a user-provided container override).
// It has effect only when the RestrictEnvVars option of the container config
// is enabled.
// Environment variables defined via envFrom aren't included since their names
// can't be determined without resolving the referenced resources.
func EnvVarNamesFromContainer(containers []corev1.Container) ReloaderOption {
	return func(c *ConfigReloader) {
		c.containers = append(c.containers, containers...)
	}
}

// CreateConfigReloader returns the definition of the config-reloader
// container. The container is named "init-config-reloader" when the
// InitContainer option is set, "config-reloader" otherwise.
func CreateConfigReloader(options ...ReloaderOption) corev1.Container {
	var configReloader ConfigReloader
	for _, option := range options {
		option(&configReloader)
	}

	configReloader.name = ConfigReloaderContainerName
	portName := "reloader-web"
	if configReloader.initContainer {
		configReloader.name = InitConfigReloaderContainerName
		portName = "reloader-init"
	}

	var (
		args    = make([]string, 0)
		envVars = []corev1.EnvVar{
			{
				Name: PodNameEnvVar,
				ValueFrom: &corev1.EnvVarSource{
					FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
				},
			},
		}
		ports []corev1.ContainerPort
	)

	if configReloader.withNodeNameEnv {
		envVars = append(envVars, corev1.EnvVar{
			Name: NodeNameEnvVar,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
			},
		})
	}

	if configReloader.initContainer {
		args = append(args, fmt.Sprintf("--watch-interval=%d", 0))
	}

	if configReloader.listenLocal {
		args = append(args, fmt.Sprintf("--listen-address=%s:%d", configReloader.localHost, configReloaderPort))
	} else {
		port := configReloaderPort
		// Use distinct ports for the init and "regular" containers to avoid
		// warnings from the k8s client.
		if configReloader.initContainer {
			port = initConfigReloaderPort
		}

		args = append(args, fmt.Sprintf("--listen-address=:%d", port))

		ports = append(
			ports,
			corev1.ContainerPort{
				Name:          portName,
				ContainerPort: int32(port),
				Protocol:      corev1.ProtocolTCP,
			},
		)
	}

	if len(configReloader.webConfigFile) > 0 {
		args = append(args, fmt.Sprintf("--web-config-file=%s", configReloader.webConfigFile))
	}

	if configReloader.useSignal {
		args = append(args, "--reload-method=signal")
		if len(configReloader.runtimeInfoURL.String()) > 0 {
			args = append(args, fmt.Sprintf("--runtimeinfo-url=%s", configReloader.runtimeInfoURL.String()))
		}
	} else {
		// Don't set the --reload-method argument in case the operator is
		// configured with an older version of the config reloader.
		if len(configReloader.reloadURL.String()) > 0 {
			args = append(args, fmt.Sprintf("--reload-url=%s", configReloader.reloadURL.String()))
		}
	}

	if len(configReloader.configFile) > 0 {
		args = append(args, fmt.Sprintf("--config-file=%s", configReloader.configFile))
		// HACK: Watch the config file's parent directory to speed up config reloads.
		// Without this, reloads are gated on the reloader's defaultWatchInterval (every ~3 minutes).
		// By watching the directory, reloads are instead driven by kubelet's config sync frequency only.
		//
		// Note: watching the directory rather than the file directly is also the fsnotify recommended
		// approach, as atomic file writes (used by kubelet) can silently break file watchers:
		// https://github.com/fsnotify/fsnotify/blob/a9bc2e01792f868516acf80817f7d7d7b3315409/README.md?plain=1#L128
		//
		// Hack applied here as all reloader configurations should flow through this path.
		confDir := filepath.Dir(configReloader.configFile)
		if !slices.Contains(configReloader.watchedDirectories, confDir) {
			configReloader.watchedDirectories = append(configReloader.watchedDirectories, confDir)
		}
	}

	if len(configReloader.configEnvsubstFile) > 0 {
		args = append(args, fmt.Sprintf("--config-envsubst-file=%s", configReloader.configEnvsubstFile))
	}

	if len(configReloader.watchedDirectories) > 0 {
		for _, directory := range configReloader.watchedDirectories {
			args = append(args, fmt.Sprintf("--watched-dir=%s", directory))
		}
	}

	if configReloader.logLevel != "" && configReloader.logLevel != "info" {
		args = append(args, fmt.Sprintf("--log-level=%s", configReloader.logLevel))
	}

	if configReloader.logFormat != "" && configReloader.logFormat != "logfmt" {
		args = append(args, fmt.Sprintf("--log-format=%s", configReloader.logFormat))
	}

	if configReloader.shard != nil {
		envVars = append(envVars, corev1.EnvVar{
			Name:  ShardEnvVar,
			Value: strconv.Itoa(int(*configReloader.shard)),
		})
	}

	if configReloader.zone != "" {
		envVars = append(envVars, corev1.EnvVar{
			Name:  TopologyZoneEnvVar,
			Value: configReloader.zone,
		})
	}

	if configReloader.inzoneShard != nil {
		envVars = append(envVars, corev1.EnvVar{
			Name:  InzoneShardEnvVar,
			Value: strconv.Itoa(int(*configReloader.inzoneShard)),
		})
	}

	if configReloader.config.RestrictEnvVars {
		// Restrict the config reloader to the environment variables injected
		// into the container.
		allowedEnvVars := make([]string, 0, len(envVars))
		for _, envVar := range envVars {
			allowedEnvVars = append(allowedEnvVars, envVar.Name)
		}

		// Add the environment variables defined in the container with the
		// same name (e.g. a user-provided container override), skipping
		// duplicates.
		for _, container := range configReloader.containers {
			if container.Name != configReloader.name {
				continue
			}

			for _, envVar := range container.Env {
				if envVar.Name == "" || slices.Contains(allowedEnvVars, envVar.Name) {
					continue
				}
				allowedEnvVars = append(allowedEnvVars, envVar.Name)
			}
		}
		slices.Sort(allowedEnvVars)

		args = append(args, fmt.Sprintf("--allowed-environment-variables=%s", strings.Join(allowedEnvVars, ",")))
	}

	c := corev1.Container{
		Name:                     configReloader.name,
		Image:                    configReloader.config.Image,
		ImagePullPolicy:          configReloader.imagePullPolicy,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Env:                      envVars,
		Command:                  []string{"/bin/prometheus-config-reloader"},
		Args:                     args,
		Ports:                    ports,
		VolumeMounts:             configReloader.volumeMounts,
		Resources:                configReloader.config.ResourceRequirements(),
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		},
	}

	if !configReloader.initContainer && configReloader.config.EnableProbes {
		c = configReloader.addProbes(c)
	}

	return c
}

func (cr *ConfigReloader) addProbes(c corev1.Container) corev1.Container {
	probePath := path.Clean("/healthz")
	handler := corev1.ProbeHandler{}
	if cr.listenLocal {
		probeURL := url.URL{
			Scheme: "http",
			Host:   fmt.Sprintf("localhost:%d", configReloaderPort),
			Path:   probePath,
		}
		handler.Exec = ExecAction(probeURL.String())
	} else {
		handler.HTTPGet = &corev1.HTTPGetAction{
			Path: probePath,
			Port: intstr.FromInt(configReloaderPort),
		}
	}

	c.LivenessProbe = &corev1.Probe{ProbeHandler: handler}
	c.ReadinessProbe = &corev1.Probe{ProbeHandler: handler}
	c.StartupProbe = &corev1.Probe{ProbeHandler: handler}

	return c
}
