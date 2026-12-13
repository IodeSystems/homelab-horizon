/**
 * Zod schemas for API response validation.
 *
 * These schemas validate that API responses match the expected shape at runtime.
 * If the Go backend changes a field name or type, the validation will throw
 * immediately in dev instead of silently producing `undefined`.
 *
 * After tygo generates types, these schemas should be kept in sync with
 * generated-types.ts. A mismatch between the zod schema and the generated
 * type will cause a tsc error.
 */
import { z } from "zod/v4";

// Auth
export const AuthStatusSchema = z.object({
  authenticated: z.boolean(),
  method: z.enum(["cookie", "vpn"]).optional(),
});

export const LoginResponseSchema = z.object({
  ok: z.boolean(),
  error: z.string().optional(),
  invite: z.boolean().optional(),
  redirect: z.string().optional(),
});

// Dashboard
export const PeerSyncStatusSchema = z.object({
  primaryId: z.string(),
  pullCount: z.number(),
  lastPullAt: z.number().optional(),
  lastSuccessAt: z.number().optional(),
  lastApplyAt: z.number().optional(),
  lastError: z.string().optional(),
});

export const DashboardDataSchema = z.object({
  serviceCount: z.number(),
  domainCount: z.number(),
  zoneCount: z.number(),
  peerCount: z.number(),
  haproxyRunning: z.boolean(),
  sslEnabled: z.boolean(),
  version: z.string(),
  checksTotal: z.number(),
  checksHealthy: z.number(),
  checksFailed: z.number(),
  peerSync: PeerSyncStatusSchema.optional(),
});

// Services
const HealthCheckSchema = z
  .object({
    path: z.string(),
  })
  .optional();

const DeployConfigSchema = z
  .object({
    nextBackend: z.string(),
    activeSlot: z.string(),
    balance: z.string(),
  })
  .optional();

const ServiceStatusSchema = z.object({
  internalDNSUp: z.boolean(),
  internalDNSResolved: z.string().optional(),
  externalDNSUp: z.boolean(),
  externalDNSResolved: z.string().optional(),
  proxyUp: z.boolean(),
  proxyError: z.string().optional(),
  proxyState: z.string().optional(),
  proxyNextState: z.string().optional(),
});

export const ServiceSchema = z.object({
  // Reserved slot. Must be listed or zod strips it, and every edit would
  // silently un-park the service — the server assigns this from the request.
  dormant: z.boolean().optional(),
  dormantReason: z.string().optional(),
  // Layer-4 port forwards. Listed for the same reason as dormant: the edit
  // path replaces them from the request, so a stripped field deletes them.
  forwards: z
    .array(
      z.object({
        proto: z.string(),
        port: z.number(),
        backend: z.string(),
        name: z.string().optional(),
        description: z.string().optional(),
      }),
    )
    .optional(),
  name: z.string(),
  // Which project (and rung) the service belongs to. Listed for the same
  // reason as `dormant`: a zod object STRIPS what it does not name, so without
  // these two lines the server's `project` never reached the client and every
  // project-scoped screen selected nothing — an empty list that looks exactly
  // like a project with no services. Both are optional on the record: naming no
  // project at all is explicitly legal and permanent.
  project: z.string().optional(),
  environment: z.string().optional(),
  domains: z.array(z.string()),
  internalDNS: z.object({ ip: z.string() }).optional(),
  externalDNS: z
    .object({
      ip: z.string(),
      ips: z.array(z.string()).optional(),
      configuredIPs: z.array(z.string()).optional(),
      ttl: z.number(),
    })
    .optional(),
  proxy: z
    .object({
      backend: z.string(),
      healthCheck: HealthCheckSchema,
      internalOnly: z.boolean(),
      deploy: DeployConfigSchema,
    })
    .optional(),
  integrations: z
    .object({
      metrics: z
        .object({
          enabled: z.boolean(),
          path: z.string().optional(),
          bearer: z.string().optional(),
        })
        .optional(),
    })
    .optional(),
  status: ServiceStatusSchema,
});

export const ServicesSchema = z.array(ServiceSchema);

// Domains
export const DomainAnalysisSchema = z.object({
  domain: z.string(),
  zoneName: z.string(),
  zoneHasSSL: z.boolean(),
  hasZone: z.boolean(),
  serviceName: z.string(),
  hasService: z.boolean(),
  hasInternalDNS: z.boolean(),
  internalIP: z.string(),
  hasExternalDNS: z.boolean(),
  externalIP: z.string(),
  externalIPs: z.array(z.string()).optional(),
  dnsmasqResolvedIP: z.string(),
  remoteResolvedIP: z.string(),
  dnsmasqDNSMatch: z.boolean(),
  remoteDNSMatch: z.boolean(),
  hasProxy: z.boolean(),
  proxyBackend: z.string(),
  internalOnly: z.boolean(),
  hasHealthCheck: z.boolean(),
  healthPath: z.string(),
  hasSSLCoverage: z.boolean(),
  certExists: z.boolean(),
  certExpiry: z.string(),
  certDomain: z.string(),
  canEnableHTTPS: z.boolean(),
  neededSubZone: z.string(),
  neededSubZoneDisplay: z.string(),
  canRequestCert: z.boolean(),
  canSyncDNS: z.boolean(),
  coveredBy: z.string().optional(),
  isRedundant: z.boolean(),
  absorbedDomains: z.array(z.object({ domain: z.string(), service: z.string().optional() })).optional(),
});

export const SSLGapSchema = z.object({
  domain: z.string(),
  zoneName: z.string(),
  subZone: z.string(),
  display: z.string(),
  reason: z.string(),
});

export const ZoneSSLStatusSchema = z.object({
  zoneName: z.string(),
  sslEnabled: z.boolean(),
  configuredDomains: z.array(z.string()),
  actualSANs: z.array(z.string()),
  certExists: z.boolean(),
  certExpiry: z.string(),
  certIssuer: z.string(),
  missingSANs: z.array(z.string()),
  extraSANs: z.array(z.string()),
});

export const DomainsDataSchema = z.object({
  domains: z.array(DomainAnalysisSchema),
  totalCount: z.number(),
  intDNSCount: z.number(),
  extDNSCount: z.number(),
  httpsCount: z.number(),
  proxyCount: z.number(),
  sslGaps: z.array(SSLGapSchema),
  zoneSSLStatuses: z.array(ZoneSSLStatusSchema),
});

// VPN
export const VPNPeerSchema = z.object({
  name: z.string(),
  publicKey: z.string(),
  allowedIPs: z.string(),
  // omitempty: absent for a peer that never connected (#2: not blank).
  endpoint: z.string().optional(),
  latestHandshake: z.string().optional(),
  transferRx: z.string().optional(),
  transferTx: z.string().optional(),
  online: z.boolean(),
  isAdmin: z.boolean(),
  profile: z.string(),
  // Attributed project; "" is global (always sent).
  project: z.string(),
  mfaEnrolled: z.boolean(),
  mfaSessionActive: z.boolean(),
  mfaSessionExpiry: z.string().optional(),
  tag: z.string(),
  mfaExempt: z.string().optional(),
});

export const VPNPeersSchema = z.array(VPNPeerSchema);

export const AddPeerResponseSchema = z.object({
  ok: z.boolean(),
  config: z.string(),
  qrCode: z.string(),
});

export const PeerConfigResponseSchema = z.object({
  ok: z.boolean(),
  config: z.string(),
  qrCode: z.string(),
});

export const RekeyPeerResponseSchema = z.object({
  ok: z.boolean(),
  config: z.string(),
  qrCode: z.string(),
  shareToken: z.string().optional(),
  shareURL: z.string().optional(),
  staged: z.boolean(),
  expiresAt: z.string().optional(),
});

export const ConfigShareSchema = z.object({
  token: z.string(),
  url: z.string(),
  peerName: z.string(),
});

export const ConfigSharesSchema = z.array(ConfigShareSchema);

export const InviteSchema = z.object({
  id: z.string(),
  name: z.string(),
  profile: z.string(),
  user: z.string(),
  expiresAt: z.string(),
});

export const InvitesSchema = z.array(InviteSchema);

export const CreateInviteResponseSchema = z.object({
  ok: z.boolean(),
  url: z.string(),
  id: z.string(),
  name: z.string(),
  profile: z.string(),
  user: z.string(),
  expiresAt: z.string(),
});

// Zones
export const ZoneSchema = z.object({
  name: z.string(),
  zoneId: z.string(),
  sslEnabled: z.boolean(),
  sslEmail: z.string().optional(), // omitempty
  subZones: z.array(z.string()),
  providerType: z.string().optional(), // omitempty
});

export const ZonesSchema = z.array(ZoneSchema);

// Zone DNS records (live at the provider, tagged with whether HZ manages them)
export const DNSRecordSchema = z.object({
  name: z.string(),
  type: z.string(),
  value: z.string(),
  ttl: z.number(),
  owner: z.string(),
});

export const ZoneRecordsResponseSchema = z.object({
  zone: z.string(),
  records: z.array(DNSRecordSchema),
});

// DNS drift — an out-of-band change at a provider that halts all DNS sync
// until an operator reviews and clears it.
export const DNSDriftInfoSchema = z.object({
  zone: z.string(),
  name: z.string(),
  type: z.string(),
  expected: z.array(z.string()),
  live: z.array(z.string()),
  detectedAt: z.number(),
});

export const DNSDriftStatusResponseSchema = z.object({
  blocked: z.boolean(),
  detail: DNSDriftInfoSchema.optional(),
});

// Settings
export const HAProxyStatusSchema = z.object({
  running: z.boolean(),
  configExists: z.boolean(),
  version: z.string(),
  enabled: z.boolean(),
  httpPort: z.number(),
  httpsPort: z.number(),
});

export const SSLStatusSchema = z.object({
  enabled: z.boolean(),
  certDir: z.string(),
  haproxyCertDir: z.string(),
});

export const CheckStatusSchema = z.object({
  name: z.string(),
  type: z.string(),
  target: z.string(),
  status: z.string(),
  last_check: z.string(),
  last_error: z.string().optional(),
  interval: z.number(),
  enabled: z.boolean(),
  auto_gen: z.boolean(),
  // Attributed project; "" is global (always sent).
  project: z.string(),
  // Set when the result came from a remote hz-probe agent rather than hz.
  vantage: z.string().optional(),
});

// One outside-in vantage: its configuration, and what hz learned by polling.
export const RemoteProbeSchema = z.object({
  name: z.string(),
  // "push" (agent reports in) or "pull" (hz dials it).
  mode: z.string(),
  url: z.string(),
  enabled: z.boolean(),
  poll: z.number(),
  probe: z.number(),
  timeout: z.number(),
  resolvers: z.array(z.string()).optional(),
  pinSha256: z.string().optional(),
  hasToken: z.boolean(),
  hasNtfyUrl: z.boolean(),
  hasNtfyToken: z.boolean(),
  reachable: z.boolean(),
  polled: z.boolean(),
  lastPoll: z.string(),
  lastGood: z.string(),
  lastError: z.string().optional(),
  agentVantage: z.string().optional(),
  agentVersion: z.string().optional(),
  expectedAgentVersion: z.string().optional(),
  agentOutdated: z.boolean(),
  targetsVersion: z.string().optional(),
  targetCount: z.number(),
  checkCount: z.number(),
});

export const RemoteProbeListSchema = z.array(RemoteProbeSchema);

export const RemoteProbeTestSchema = z.object({
  ok: z.boolean(),
  error: z.string().optional(),
  latencyMs: z.number(),
  agentVantage: z.string().optional(),
  agentVersion: z.string().optional(),
  targetsVersion: z.string().optional(),
  targetCount: z.number(),
  wantTargets: z.boolean(),
  // The certificate the agent presented, when tested without a pin.
  certSha256: z.string().optional(),
  certTrusted: z.boolean(),
  certSubject: z.string().optional(),
  certNotAfter: z.string().optional(),
});

// The edge diagnosis: one verdict per public name per vantage.
//
// `evidence` and `diagnoses` are required rather than optional on purpose. The
// server never sends null for either — an empty list is an answer ("no rung
// was climbed", "nothing is being watched") and marking them optional here
// would let a client that silently received nothing render the same as one
// that received an empty answer.
export const ProbeDiagnosisSchema = z.object({
  target: z.string(),
  host: z.string(),
  vantage: z.string(),
  status: z.string(),
  cause: z.string(),
  device: z.string(),
  hzCanFix: z.boolean(),
  summary: z.string(),
  fix: z.string(),
  confirm: z.string(),
  evidence: z.array(z.string()),
  at: z.string(),
});

export const ProbeDiagnosisDataSchema = z.object({
  vantages: z.number(),
  diagnoses: z.array(ProbeDiagnosisSchema),
});

export const RemoteProbeTokenSchema = z.object({
  token: z.string(),
  // Where the install routes are actually served — the public/kiosk vhost,
  // which is not the admin origin the operator is looking at.
  installBase: z.string(),
});

export const SystemConfigSchema = z.object({
  publicIP: z.string(),
  publicIPOverride: z.string().optional(),
  publicIPLastChecked: z.number().optional(),
  publicIPStale: z.boolean(),
  publicIPMaxAge: z.number(),
  localInterface: z.string(),
  dnsmasqEnabled: z.boolean(),
  vpnAdmins: z.array(z.string()),
});

export const PublicIPStatusSchema = z.object({
  publicIP: z.string(),
  publicIPOverride: z.string().optional(),
  publicIPLastChecked: z.number().optional(),
  publicIPStale: z.boolean(),
  publicIPMaxAge: z.number(),
  error: z.string().optional(),
});

export const SettingsDataSchema = z.object({
  zones: z.array(ZoneSchema),
  haproxy: HAProxyStatusSchema,
  ssl: SSLStatusSchema,
  checks: z.array(CheckStatusSchema),
  config: SystemConfigSchema,
});

export const HAProxyConfigPreviewSchema = z.object({
  config: z.string(),
});

// Domain SSL mutations
export const DomainSSLAddResponseSchema = z.object({
  ok: z.boolean(),
  zone: z.string(),
  subZone: z.string(),
});

// Bans
export const BanEntrySchema = z.object({
  ip: z.string(),
  // omitempty on the wire: absent means 0 / none.
  timeout: z.number().optional(),
  createdAt: z.number(),
  expiresAt: z.number().optional(),
  reason: z.string().optional(),
  service: z.string().optional(),
  // Attributed project; "" is global (always sent).
  project: z.string(),
});

export const BanListResponseSchema = z.object({
  bans: z.array(BanEntrySchema),
});

// Check history
export const CheckResultSchema = z.object({
  timestamp: z.string(),
  status: z.string(),
  latency: z.number(),
  error: z.string().optional(),
});

export const CheckHistoryResponseSchema = z.object({
  name: z.string(),
  results: z.array(CheckResultSchema),
});

export const ChecksListSchema = z.array(CheckStatusSchema);

export const FieldChangeSchema = z.object({
  path: z.string(),
  before: z.string().optional(),
  after: z.string().optional(),
});

export const PendingItemSchema = z.object({
  kind: z.string(),
  name: z.string(),
  change: z.string(),
  fields: z.array(FieldChangeSchema).optional(),
});

export const PendingChangesSchema = z.object({
  hasPending: z.boolean(),
  count: z.number(),
  items: z.array(PendingItemSchema),
});

// Observability topology (declared hosts + Prometheus exporters)
export const HostDeclSchema = z.object({
  name: z.string(),
  ip: z.string(),
  labels: z.record(z.string(), z.string()).optional(),
});

export const ExporterSchema = z.object({
  job: z.string(),
  mode: z.string().optional(),
  targets: z.array(z.string()).optional(),
  port: z.number().optional(),
  hosts: z.array(z.string()).optional(),
  path: z.string().optional(),
  bearer: z.string().optional(),
  labels: z.record(z.string(), z.string()).optional(),
});

export const ExporterTargetSchema = z.object({
  job: z.string(),
  address: z.string(),
  path: z.string(),
  paths: z.array(z.string()).optional(),
  labels: z.record(z.string(), z.string()).optional(),
  alive: z.boolean(),
});

export const TopologyDataSchema = z.object({
  hosts: z.array(HostDeclSchema),
  // The reserved "@self" pseudo-host: this instance's own LAN address. Not a
  // declaration and never edited — present so a client can show what @self
  // resolves to. Defaulted because a server from before it existed omits it.
  selfHost: HostDeclSchema.default({ name: "self", ip: "" }),
  exporters: z.array(ExporterSchema),
  targets: z.array(ExporterTargetSchema),
  knownHosts: z.array(z.string()),
  scrapeExclusions: z.array(z.string()).default([]),
});

export const ScrapeTokenRespSchema = z.object({
  token: z.string(),
});

// Service metrics-path scan
export const ServiceScanSlotSchema = z.object({
  slot: z.string().optional(),
  address: z.string(),
  path: z.string(),
  ok: z.boolean(),
});

export const ServiceScanMetricsRespSchema = z.object({
  name: z.string(),
  suggestedPath: z.string().optional(),
  candidates: z.array(z.string()),
  slots: z.array(ServiceScanSlotSchema),
});

// Ports (reservations + allocation exclusions)
export const HostPortEntrySchema = z.object({
  port: z.string(),
  proto: z.string(),
  service: z.string(),
  domain: z.string().optional(),
  // The owning service's project; "" is global (always sent).
  project: z.string(),
});

export const PortRangeSchema = z.object({
  from: z.number(),
  to: z.number().optional(),
  note: z.string().optional(),
  // Attributed project; absent is global.
  project: z.string().optional(),
});

export const PortExclusionsRespSchema = z.object({
  builtin: z.array(PortRangeSchema),
  custom: z.array(PortRangeSchema),
});

export const HostPortMapResponseSchema = z.object({
  hosts: z.record(z.string(), z.array(HostPortEntrySchema)),
  exclusions: PortExclusionsRespSchema,
});

// Service deletion preview
export const ServiceDeleteOrphanSchema = z.object({
  kind: z.string(),
  action: z.string(),
  domain: z.string(),
  detail: z.string(),
  zone: z.string().optional(),
  subZone: z.string().optional(),
  recordType: z.string().optional(),
  values: z.array(z.string()).optional(),
  ttl: z.number().optional(),
});

export const ServiceDeletePreviewResponseSchema = z.object({
  service: z.string(),
  domains: z.array(z.string()),
  orphans: z.array(ServiceDeleteOrphanSchema),
});

// The agent fleet read (GET /api/v1/agent/observed) — the drift screen's data.
//
// `state`, `generationMatch` and a change's `kind` are validated as plain
// strings rather than z.enum, deliberately. The screen parses each of them
// into a closed union itself and renders anything it does not recognise as "hz
// said something this screen does not know", which is the honest answer when
// the backend grows a fifth state. A z.enum here would log a dev warning and
// then hand the component the unknown value anyway — the same outcome, plus
// noise, minus the on-screen admission.
export const AgentChangeSchema = z.object({
  subsystem: z.string(),
  target: z.string(),
  kind: z.string(),
  detail: z.string().optional(),
});

export const AgentIPTablesRuleSchema = z.object({
  table: z.string(),
  chain: z.string(),
  args: z.array(z.string()),
  canonical: z.string(),
  display: z.string(),
  state: z.string(),
  reason: z.string().optional(),
});

export const AgentIPTablesSchema = z.object({
  readable: z.boolean(),
  why: z.string().optional(),
  rules: z.array(AgentIPTablesRuleSchema),
  summary: z.object({
    expected: z.number(),
    stale: z.number(),
    blessed: z.number(),
    unknown: z.number(),
  }),
});

export const AgentObservationSchema = z.object({
  machine: z.string(),
  state: z.string(),
  enrolled: z.boolean(),
  reportedAt: z.string().optional(),
  ageSeconds: z.number(),
  sameSince: z.string().optional(),
  sameForSeconds: z.number(),
  staleAfterSeconds: z.number(),
  generation: z.string().optional(),
  desiredGeneration: z.string().optional(),
  generationMatch: z.string(),
  inSync: z.boolean(),
  pending: z.number(),
  unknown: z.number(),
  applying: z.boolean(),
  agentVersion: z.string().optional(),
  truncated: z.boolean(),
  changes: z.array(AgentChangeSchema),
  iptables: AgentIPTablesSchema.optional(),
});

export const AgentObservedResponseSchema = z.object({
  machines: z.array(AgentObservationSchema),
  serverTime: z.string(),
});

// Proposals (internal/apitypes/proposals.go)
export const ProposalOpSchema = z.object({
  method: z.string(),
  path: z.string(),
  body: z.unknown().optional(),
});

export const ProposalOpResultSchema = z.object({
  status: z.number(),
  body: z.string(),
});

export const ProposalRespSchema = z.object({
  id: z.string(),
  proposedBy: z.string(),
  title: z.string(),
  reason: z.string(),
  ops: z.array(ProposalOpSchema),
  sync: z.boolean(),
  state: z.enum(["pending", "rejected", "applying", "applied", "failed"]),
  createdAt: z.string(),
  decidedBy: z.string().optional(),
  decidedAt: z.string().optional(),
  note: z.string().optional(),
  result: z.array(ProposalOpResultSchema).optional(),
  syncStarted: z.boolean().optional(),
  preview: z.array(PendingItemSchema).optional(),
  previewNote: z.string().optional(),
});

export const ProposalListRespSchema = z.object({
  proposals: z.array(ProposalRespSchema),
});

export const ProposerTokenRespSchema = z.object({
  id: z.string(),
  name: z.string(),
  createdBy: z.string(),
  createdAt: z.string(),
  lastUsedAt: z.string().optional(),
  revokedAt: z.string().optional(),
});

export const ProposerTokenListRespSchema = z.object({
  tokens: z.array(ProposerTokenRespSchema),
});

export const ProposerTokenCreateRespSchema = z.object({
  token: z.string(),
  meta: ProposerTokenRespSchema,
});
