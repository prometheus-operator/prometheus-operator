local defaults = {
  local defaults = self,
  name: 'prometheus-operator',
  namespace: error 'must provide namespace',
  version: error 'must provide version',
  image: error 'must provide image',
  configReloaderImage: error 'must provide configReloaderImage',
  configReloaderResources: {
    limits: { cpu: '', memory: '' },
    requests: { cpu: '', memory: '' },
  },
  enableReloaderProbes: false,
  repairPolicy: '',  // can be 'none' (default), 'delete' or 'evict'
  goGC: '30',
  port: 8080,
  resources: {
    limits: { cpu: '200m', memory: '200Mi' },
    requests: { cpu: '100m', memory: '100Mi' },
  },
  commonLabels:: {
    'app.kubernetes.io/name': 'prometheus-operator',
    'app.kubernetes.io/version': defaults.version,
    'app.kubernetes.io/component': 'controller',
  },
  selectorLabels:: {
    [labelName]: defaults.commonLabels[labelName]
    for labelName in std.objectFields(defaults.commonLabels)
    if !std.setMember(labelName, ['app.kubernetes.io/version'])
  },
  enableAlertmanagerConfigV1beta1: false,
  kubeletService: 'kube-system/kubelet',
  kubeletEndpointsEnabled: true,
  kubeletEndpointSliceEnabled: false,
};

function(params) {
  local po = self,
  config:: defaults + params,

  // Prefixing with 0 to ensure these manifests are listed and therefore created first.
  '0alertmanagerCustomResourceDefinition': import 'alertmanagers-crd.json',
  '0alertmanagerConfigCustomResourceDefinition': (import 'alertmanagerconfigs-crd.json') +
                                                 if po.config.enableAlertmanagerConfigV1beta1 then
                                                   (import 'alertmanagerconfigs-v1beta1-crd.libsonnet')
                                                 else {},
  '0prometheusagentCustomResourceDefinition': import 'prometheusagents-crd.json',
  '0prometheusCustomResourceDefinition': import 'prometheuses-crd.json',
  '0servicemonitorCustomResourceDefinition': import 'servicemonitors-crd.json',
  '0podmonitorCustomResourceDefinition': import 'podmonitors-crd.json',
  '0probeCustomResourceDefinition': import 'probes-crd.json',
  '0prometheusruleCustomResourceDefinition': import 'prometheusrules-crd.json',
  '0thanosrulerCustomResourceDefinition': import 'thanosrulers-crd.json',
  '0scrapeconfigCustomResourceDefinition': import 'scrapeconfigs-crd.json',

  clusterRoleBinding: {
    apiVersion: 'rbac.authorization.k8s.io/v1',
    kind: 'ClusterRoleBinding',
    metadata: {
      name: po.config.name,
      labels: po.config.commonLabels,
    },
    roleRef: {
      apiGroup: 'rbac.authorization.k8s.io',
      kind: 'ClusterRole',
      name: po.config.name,
    },
    subjects: [{
      kind: 'ServiceAccount',
      name: po.config.name,
      namespace: po.config.namespace,
    }],
  },

  clusterRole: {
    apiVersion: 'rbac.authorization.k8s.io/v1',
    kind: 'ClusterRole',
    metadata: {
      name: po.config.name,
      labels: po.config.commonLabels,
    },
    rules: [
             // The operator needs the patch permission on the workload
             // resources to add/remove its finalizer.
             {
               apiGroups: ['monitoring.coreos.com'],
               resources: [
                 'alertmanagers',
                 'alertmanagers/finalizers',
                 'prometheusagents',
                 'prometheusagents/finalizers',
                 'prometheuses',
                 'prometheuses/finalizers',
                 'thanosrulers',
                 'thanosrulers/finalizers',
               ],
               verbs: ['patch'],
             },
             // The operator needs update the permission on the workload's
             // finalizers when the OwnerReferencesPermissionEnforcement
             // admission controller is enabled (it is disabled in vanilla
             // Kubernetes but enabled for some distributions, e.g. OpenShift).
             // See https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/#ownerreferencespermissionenforcement.
             {
               apiGroups: ['monitoring.coreos.com'],
               resources: [
                 'alertmanagers/finalizers',
                 'prometheusagents/finalizers',
                 'prometheuses/finalizers',
                 'thanosrulers/finalizers',
               ],
               verbs: ['update'],
             },
             {
               apiGroups: ['monitoring.coreos.com'],
               resources: [
                 'alertmanagers/status',
                 'alertmanagerconfigs/status',
                 'podmonitors/status',
                 'probes/status',
                 'prometheuses/status',
                 'prometheusagents/status',
                 'prometheusrules/status',
                 'scrapeconfigs/status',
                 'servicemonitors/status',
                 'thanosrulers/status',
               ],
               verbs: ['create', 'update', 'patch', 'delete'],
             },
             // The operator needs read permissions on all monitoring
             // resources.
             {
               apiGroups: ['monitoring.coreos.com'],
               resources: [
                 'alertmanagers',
                 'alertmanagerconfigs',
                 'podmonitors',
                 'probes',
                 'prometheusagents',
                 'prometheuses',
                 'prometheusrules',
                 'servicemonitors',
                 'scrapeconfigs',
                 'thanosrulers',
               ],
               verbs: ['get', 'list', 'watch'],
             },
             {
               apiGroups: ['apps'],
               resources: ['statefulsets'],
               verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'],
             },
             {
               apiGroups: [''],
               resources: ['configmaps', 'secrets'],
               verbs: ['get', 'list', 'watch', 'create', 'update', 'delete'],
             },
             // The operator needs the 'list' permission on pods to reconcile
             // the status of workload resources.
             {
               apiGroups: [''],
               resources: ['pods'],
               verbs: ['list'],
             },
             {
               apiGroups: [''],
               resources: [
                 'services',
                 'services/finalizers',
               ],
               verbs: ['get', 'create', 'update', 'delete'],
             },
             {
               apiGroups: [''],
               resources: ['namespaces'],
               verbs: ['get', 'list', 'watch'],
             },
             // The operator emits events during reconciliations.
             {
               apiGroups: ['events.k8s.io'],
               resources: ['events'],
               verbs: ['patch', 'create'],
             },
             // TODO: remove?
             {
               apiGroups: ['networking.k8s.io'],
               resources: ['ingresses'],
               verbs: ['get', 'list', 'watch'],
             },
             // The operator needs to validate that a storage class exists
             // during workload reconciliation.
             {
               apiGroups: ['storage.k8s.io'],
               resources: ['storageclasses'],
               verbs: ['get'],
             },
           ] + (
             if po.config.kubeletEndpointsEnabled || po.config.kubeletEndpointSliceEnabled then
               // The kubelet controller needs the read permissions on the Node resources.
               [
                 {
                   apiGroups: [''],
                   resources: ['nodes'],
                   verbs: ['list', 'watch'],
                 },
               ]
             else
               []
           ) + (
             if po.config.kubeletEndpointsEnabled then
               [
                 {
                   apiGroups: [''],
                   resources: [
                     'endpoints',
                   ],
                   verbs: ['get', 'create', 'update', 'delete'],
                 },
               ]
             else
               []
           )
           + (
             if po.config.kubeletEndpointSliceEnabled then
               [
                 {
                   apiGroups: ['discovery.k8s.io'],
                   resources: [
                     'endpointslices',
                   ],
                   verbs: ['get', 'create', 'list', 'update', 'delete'],
                 },
               ]
             else
               []
           )
           + (
             if po.config.repairPolicy == 'evict' then
               [
                 {
                   apiGroups: [''],
                   resources: [
                     'pods/eviction',
                   ],
                   verbs: ['create'],
                 },
               ]
             else if po.config.repairPolicy == 'delete' then
               [
                 // The operator needs the 'delete' permission on pods to
                 // repair broken StatefulSet rollouts.
                 {
                   apiGroups: [''],
                   resources: ['pods'],
                   verbs: ['delete'],
                 },
               ]
             else
               []
           ),
  },

  deployment:
    local optionalArg(arg, value) =
      if value != '' then [arg + '=' + value] else [];
    local enableReloaderProbesArg(value) =
      if value == true then ['--enable-config-reloader-probes=true'] else [];

    local container = {
      name: po.config.name,
      image: po.config.image,
      args: [
              '--kubelet-service=' + po.config.kubeletService,
              '--prometheus-config-reloader=' + po.config.configReloaderImage,
              '--watch-referenced-objects-in-all-namespaces=true',
              '--disable-unmanaged-prometheus-configuration=true',
            ] +
            [std.format('--kubelet-endpoints=%s', po.config.kubeletEndpointsEnabled)] +
            [std.format('--kubelet-endpointslice=%s', po.config.kubeletEndpointSliceEnabled)] +
            optionalArg('--config-reloader-cpu-limit', po.config.configReloaderResources.limits.cpu) +
            optionalArg('--config-reloader-memory-limit', po.config.configReloaderResources.limits.memory) +
            optionalArg('--config-reloader-cpu-request', po.config.configReloaderResources.requests.cpu) +
            optionalArg('--config-reloader-memory-request', po.config.configReloaderResources.requests.memory) +
            enableReloaderProbesArg(po.config.enableReloaderProbes) +
            optionalArg('--repair-policy-for-statefulsets', po.config.repairPolicy),
      ports: [{
        containerPort: po.config.port,
        name: 'http',
      }],
      resources: po.config.resources,
      env: [{ name: 'GOGC', value: po.config.goGC }],
      securityContext: {
        allowPrivilegeEscalation: false,
        readOnlyRootFilesystem: true,
        capabilities: { drop: ['ALL'] },
      },
    };
    {
      apiVersion: 'apps/v1',
      kind: 'Deployment',
      metadata: {
        name: po.config.name,
        namespace: po.config.namespace,
        labels: po.config.commonLabels,
      },
      spec: {
        replicas: 1,
        selector: { matchLabels: po.config.selectorLabels },
        template: {
          metadata: {
            labels: po.config.commonLabels,
            annotations: {
              'kubectl.kubernetes.io/default-container': container.name,
            },
          },
          spec: {
            containers: [container],
            nodeSelector: {
              'kubernetes.io/os': 'linux',
            },

            securityContext: {
              runAsNonRoot: true,
              runAsUser: 65534,
              seccompProfile: { type: 'RuntimeDefault' },
            },
            serviceAccountName: po.config.name,
            automountServiceAccountToken: true,
          },
        },
      },
    },

  serviceAccount: {
    apiVersion: 'v1',
    kind: 'ServiceAccount',
    metadata: {
      name: po.config.name,
      namespace: po.config.namespace,
      labels: po.config.commonLabels,
    },
    automountServiceAccountToken: false,
  },

  service: {
    apiVersion: 'v1',
    kind: 'Service',
    metadata: {
      name: po.config.name,
      namespace: po.config.namespace,
      labels: po.config.commonLabels,
    },
    spec: {
      ports: [
        { name: 'http', targetPort: 'http', port: po.config.port },
      ],
      selector: po.config.selectorLabels,
      clusterIP: 'None',
    },
  },

  serviceMonitor: {
    apiVersion: 'monitoring.coreos.com/v1',
    kind: 'ServiceMonitor',
    metadata: {
      name: 'prometheus-operator',
      namespace: po.config.namespace,
      labels: po.config.commonLabels,
    },
    spec: {
      endpoints: [
        {
          port: 'http',
          honorLabels: true,
        },
      ],
      selector: {
        matchLabels: po.config.selectorLabels,
      },
    },
  },
}
