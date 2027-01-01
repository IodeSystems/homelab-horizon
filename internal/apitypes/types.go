package apitypes

import (
	"encoding/json"
	"time"
)

// Error response
type ErrorResponse struct {
	Error string `json:"error"`
}

// OK response (used by many mutation endpoints)
type OKResponse struct {
	OK bool `json:"ok"`
}

// Dashboard

type DashboardResponse struct {
	ServiceCount   int    `json:"serviceCount"`
	DomainCount    int    `json:"domainCount"`
	ZoneCount      int    `json:"zoneCount"`
	PeerCount      int    `json:"peerCount"`
	HAProxyRunning bool   `json:"haproxyRunning"`
	SSLEnabled     bool   `json:"sslEnabled"`
	Version        string `json:"version"`
	ChecksTotal    int    `json:"checksTotal"`
	ChecksHealthy  int    `json:"checksHealthy"`
	ChecksFailed   int    `json:"checksFailed"`

	// PeerSync is populated only when this instance is a non-primary in a fleet.
	PeerSync *PeerSyncStatus `json:"peerSync,omitempty"`
}

// PeerSyncStatus surfaces the peer-sync pull-loop state to the dashboard so
// operators can spot a non-primary that has stopped converging without
// having to scrape logs. See plan/plan.md Phase 1 hardening item 5.
type PeerSyncStatus struct {
	PrimaryID     string `json:"primaryId"`               // peer id this instance is pulling from
	PullCount     int    `json:"pullCount"`               // total pull attempts since startup
	LastPullAt    int64  `json:"lastPullAt,omitempty"`    // unix seconds, 0 if never
	LastSuccessAt int64  `json:"lastSuccessAt,omitempty"` // unix seconds, 0 if never
	LastApplyAt   int64  `json:"lastApplyAt,omitempty"`   // unix seconds, 0 if never
	LastError     string `json:"lastError,omitempty"`     // empty if last attempt succeeded
}

// Services

type HealthCheckResp struct {
	Path string `json:"path"`
}

type DeployResp struct {
	NextBackend string `json:"nextBackend"`
	ActiveSlot  string `json:"activeSlot"`
	Balance     string `json:"balance"`
}

type ProxyResp struct {
	Backend            string             `json:"backend"`
	StaticRoot         string             `json:"staticRoot,omitempty"` // absolute dir served as static files (mutually exclusive with backend)
	Self               bool               `json:"self,omitempty"`       // route to this hz instance's own admin UI
	ServedBy           string             `json:"servedBy,omitempty"`   // resolved runtime address HAProxy routes to (static/self: hz's loopback)
	SPA                bool               `json:"spa,omitempty"`        // static only: serve index.html for unknown non-asset paths
	HealthCheck        *HealthCheckResp   `json:"healthCheck,omitempty"`
	InternalOnly       bool               `json:"internalOnly"`
	Deploy             *DeployResp        `json:"deploy,omitempty"`
	MaintenancePageMD5 string             `json:"maintenancePageMD5,omitempty"`
	Timeouts           *ProxyTimeoutsResp `json:"timeouts,omitempty"`
	BackendProto       string             `json:"backendProto,omitempty"` // "" = HTTP/1.1, "h2" = cleartext HTTP/2, "https" = HTTP/1.1 over TLS, backend cert NOT verified
	PublicPaths        []string           `json:"publicPaths,omitempty"`  // path prefixes exempt from internalOnly
}

// ProxyTimeoutsResp surfaces per-backend HAProxy timeout overrides (seconds).
// A zero/omitted field means the HAProxy defaults section applies.
type ProxyTimeoutsResp struct {
	ConnectSeconds int `json:"connectSeconds,omitempty"`
	ServerSeconds  int `json:"serverSeconds,omitempty"`
	TunnelSeconds  int `json:"tunnelSeconds,omitempty"`
}

type InternalDNSResp struct {
	IP string `json:"ip"`
}

type ExternalDNSResp struct {
	// IP / IPs are the *resolved* IPs the service currently publishes —
	// either the user's explicit ConfiguredIPs or the host fallback. Use
	// these for display and DNS-status checks.
	IP  string   `json:"ip"`
	IPs []string `json:"ips,omitempty"`
	// ConfiguredIPs is the user-set list. Empty means "use the host's
	// public IP fallback". UI edit forms should use this to populate the
	// IP field — pre-filling with the resolved fallback would silently
	// turn auto-resolution into a per-service static override on save.
	ConfiguredIPs []string `json:"configuredIPs,omitempty"`
	TTL           int      `json:"ttl"`
}

// EnvironmentResp is one declared rung: which project it belongs to, its name, its
// posture, the environment it promotes from, and the version it declares.
//
// Name and Posture are both here and are not redundant — an environment named "prod"
// may honestly sit at staging's posture, and the read surface has to be able to say so.
// Version is the *desired* version; what an instance actually reports is a separate
// axis, and the gap between them is the rollout.
type EnvironmentResp struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Posture string `json:"posture"`
	From    string `json:"from,omitempty"`
	Version string `json:"version,omitempty"`
	// Upstream is the record's field: the declared Machine (with an hz
	// marker) whose hz holds this rung's placements. "" is placed here.
	Upstream string `json:"upstream,omitempty"`
	// Placement is DERIVED server-side (projection.PlaceRung), for the reason
	// MachineResp derives MultiHomed: a client must not re-derive a judgement
	// hz already makes. Always present.
	Placement RungPlacementResp `json:"placement"`
}

// Rung placement states — projection.PlacementHere / PlacementRemote.
const (
	RungPlacementHere   = "here"
	RungPlacementRemote = "remote"
)

// RungPlacementResp is where a rung's placements are answered from. "here":
// this hz's registrations say which machines run it (placed, unplaced or —
// when they cannot be read — unknown; the client reads those). "remote":
// another hz holds them, and "no machine here" is correct, not a gap.
type RungPlacementResp struct {
	State     string `json:"state"`
	Upstream  string `json:"upstream,omitempty"`
	URL       string `json:"url,omitempty"`
	Statement string `json:"statement"`
	// Unresolved is non-empty only on records Save would refuse.
	Unresolved []ProjectionGap `json:"unresolved,omitempty"`
}

type ServiceStatus struct {
	InternalDNSUp       bool   `json:"internalDNSUp"`                 // dnsmasq resolves the primary domain
	InternalDNSResolved string `json:"internalDNSResolved,omitempty"` // actual IP from dnsmasq
	ExternalDNSUp       bool   `json:"externalDNSUp"`                 // 1.1.1.1 resolves the primary domain
	ExternalDNSResolved string `json:"externalDNSResolved,omitempty"` // actual IP from 1.1.1.1
	ProxyUp             bool   `json:"proxyUp"`                       // HAProxy backend healthy (from HAProxy socket)
	ProxyError          string `json:"proxyError,omitempty"`          // health check error
	ProxyState          string `json:"proxyState,omitempty"`          // "up", "down", "drain", "maint" (current/single backend)
	ProxyNextState      string `json:"proxyNextState,omitempty"`      // "up", "down", "drain", "maint" (next slot for deploy)
}

type ServiceResp struct {
	Name         string            `json:"name"`
	Project      string            `json:"project,omitempty"`
	Environment  string            `json:"environment,omitempty"`
	Domains      []string          `json:"domains"`
	InternalDNS  *InternalDNSResp  `json:"internalDNS,omitempty"`
	ExternalDNS  *ExternalDNSResp  `json:"externalDNS,omitempty"`
	Proxy        *ProxyResp        `json:"proxy,omitempty"`
	Integrations *IntegrationsResp `json:"integrations,omitempty"`
	Status       ServiceStatus     `json:"status"`

	// Dormant marks a reserved slot: the name, certificate and proxy entry
	// stay and nothing is expected to answer behind them. Its
	// backend-reachability checks go quiet; DNS and TLS stay live, being
	// what the reservation actually consists of.
	Dormant       bool   `json:"dormant,omitempty"`
	DormantReason string `json:"dormantReason,omitempty"`

	// Forwards are the service's layer-4 port forwards on the gateway.
	Forwards []ServiceForward `json:"forwards,omitempty"`
}

// ServiceForward is a layer-4 port forward on the gateway: traffic to the
// gateway on proto/port is DNATed to backend ("ip:port", on the gateway's
// LAN). Used for traffic HAProxy cannot carry, such as UDP and QUIC. Shared by
// the read and write paths; an edit that omits forwards clears them.
type ServiceForward struct {
	Proto       string `json:"proto"`   // "udp" or "tcp"
	Port        int    `json:"port"`    // public port on the gateway
	Backend     string `json:"backend"` // "ip:port" on the LAN
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// FeedResp is a package feed — the apt-style repository a project's machines
// install from. Mirrors config.Feed one-to-one.
type FeedResp struct {
	URL       string `json:"url"`
	Suite     string `json:"suite"`
	Component string `json:"component"`
	KeyID     string `json:"keyId,omitempty"`
}

// ProjectResp is one node of the project tree and the feed it installs from,
// already resolved.
//
// Feed and ResolvedFeed are separate on purpose. Feed is what THIS project
// declares — nil for most of them. ResolvedFeed is what its machines actually
// get after walking up Parent, and FeedFrom names the project that supplied
// it. A client must never have to re-walk the tree to answer "where did this
// come from": one resolver, server-side, and the answer travels with the
// value. FeedFrom equal to Name means declared here; anything else is
// inherited; empty means there is no feed anywhere up the chain, which is
// legal.
type ProjectResp struct {
	Name         string    `json:"name"`
	Parent       string    `json:"parent,omitempty"`
	Feed         *FeedResp `json:"feed,omitempty"`
	ResolvedFeed *FeedResp `json:"resolvedFeed,omitempty"`
	FeedFrom     string    `json:"feedFrom,omitempty"`

	// Services are the services assigned to this project, by name. A project
	// may legitimately have none — it is declared before anything moves into
	// it, and the root may never hold a service at all.
	Services []string `json:"services,omitempty"`
}

// FeedSetReq declares the package repository a project's machines install from.
// Whole-record replacement, never a field-level merge: a feed wins whole when it
// resolves (see config.ResolveFeed), and a half-updated one would make "where
// did this value come from" unanswerable.
type FeedSetReq struct {
	Project   string `json:"project"`
	URL       string `json:"url"`
	Suite     string `json:"suite"`
	Component string `json:"component"`
	KeyID     string `json:"keyId,omitempty"`
}

// Declaring the model. These are the write half of ProjectResp and
// EnvironmentResp: until they landed, a project or a rung could only be created
// by `hz import --execute` or by hand-editing config.json on the gateway, and
// step 2 of the acceptance walkthrough had no command.
//
// The server owns the config and may be serving it to another request, so every
// one of these is a request to the server — the CLI never writes config.json.

// ProjectAddReq declares a project. Parent is optional; empty makes it a root.
type ProjectAddReq struct {
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`
}

// DependantResp is one record that points at the thing a removal would take,
// and how. Structured rather than a sentence in an error string so the CLI can
// render the list as a list — an operator told only "3 things depend on this"
// has to go and find them.
type DependantResp struct {
	Kind string `json:"kind"` // "project", "environment" or "service"
	Name string `json:"name"` // project name, "<project>/<environment>", or service name
	How  string `json:"how"`  // the relationship, in a sentence
}

// ProjectRmReq removes a project. Confirm is what separates a dry run from a
// write: WITHOUT it the server computes the removal and writes nothing, so
// `hz project rm` alone always shows what it would take.
//
// Cascade takes the descendant subtree, its rungs, and unassigns the services
// on them. Opt-in, never a fallback for a refusal: a removal that quietly
// unassigned services would change records the operator never named.
type ProjectRmReq struct {
	Name    string `json:"name"`
	Cascade bool   `json:"cascade,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// EnvironmentAddReq declares a rung. Posture is required and closed to the three
// config.Postures ranks — a value outside them compares below dev against every
// other rung, which would make every promotion into it look upward.
type EnvironmentAddReq struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Posture string `json:"posture"`
	From    string `json:"from,omitempty"`
	Version string `json:"version,omitempty"`
	// Upstream names a declared hz instance (HZInstanceResp); "" is placed here.
	Upstream string `json:"upstream,omitempty"`
}

// EnvironmentSetReq patches one rung. Every settable field is a POINTER, and
// that is the contract: nil means "leave this alone", non-nil means "make it
// this", and a non-nil empty string clears From or Version.
//
// Partial rather than whole-record, unlike FeedSetReq. A feed resolves, so a
// half-updated one makes its provenance unanswerable; a rung's three fields are
// independent facts, and making an operator restate the posture and the
// promotion edge to bump a version is how an edge gets dropped by accident.
type EnvironmentSetReq struct {
	Project string  `json:"project"`
	Name    string  `json:"name"`
	Posture *string `json:"posture,omitempty"`
	From    *string `json:"from,omitempty"`
	Version *string `json:"version,omitempty"`
	// Upstream: nil leaves it, "" clears it (placed here), a name sets it —
	// refused unless it names a declared hz instance.
	Upstream *string `json:"upstream,omitempty"`
}

// EnvironmentRmReq removes a rung. Confirm and Cascade mean what they mean on
// ProjectRmReq; cascade here cuts the promotion edges INTO this rung and takes
// the services on it off it.
type EnvironmentRmReq struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Cascade bool   `json:"cascade,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// MachineResp is one declared machine: identity, owner and segment membership.
//
// IT CARRIES NO ENVIRONMENT, and that is the model rather than an omission —
// an environment is a coordinate of an INSTANCE (docs/design/architecture.md,
// "Instance, not machine, carries the environment"). Project is the OWNER,
// always present, "" meaning global: responsibility, not placement — one
// machine hosts instances from several projects whatever its owner is
// (CLAUDE.md invariant 6, amended). It carries no observed version either:
// that belongs to an instance and several instances share a box, so a
// machine-level version would report a half-finished rollout as finished.
//
// MultiHomed is derived server-side rather than left to a client counting
// Segments, for the reason ProjectResp gives about FeedFrom: a client must
// never have to re-derive a judgement hz already makes. Blast radius is the
// UNION of the segments, and a row that bridges two has to be visible as one.
//
// Enrolled says whether hz holds an agent credential for this machine — the
// hash and the issue date, which is all hz ever has. It is the one thing about
// a machine that lives beside the config rather than in it.
type MachineResp struct {
	Name     string   `json:"name"`
	Project  string   `json:"project"`
	Segments []string `json:"segments,omitempty"`
	Note     string   `json:"note,omitempty"`
	// No nested-hz marker: an hz instance is its own record since B3
	// (HZInstanceResp, /api/v1/hz-instances), never a machine.
	MultiHomed bool  `json:"multiHomed,omitempty"`
	Enrolled   bool  `json:"enrolled,omitempty"`
	EnrolledAt int64 `json:"enrolledAt,omitempty"`

	// AlreadyDeclared says the record came back unchanged because it already
	// existed, rather than because this request created it. Only `--self` can
	// produce it: that is the one add whose whole job is to reach a state
	// ("this gateway is declared"), so a second run must read as done rather
	// than as AddMachine's duplicate-name refusal. A named add still refuses —
	// there the operator asserted something about the estate, and hz telling
	// them it was already true is information they asked for.
	AlreadyDeclared bool `json:"alreadyDeclared,omitempty"`
}

// MachineAddReq declares a machine. Segments are names; there is no Segment
// record to resolve them against until phase 4 item 15, so hz checks their
// shape and not their existence.
//
// Note is REQUIRED when Segments names more than one: forwarding between a
// machine's own segment interfaces is denied by default and a machine that
// bridges them is a declared exception with a reason, not a default.
type MachineAddReq struct {
	Name string `json:"name"`
	// Project is the owning project; empty is global. Must be declared.
	Project  string   `json:"project,omitempty"`
	Segments []string `json:"segments,omitempty"`
	Note     string   `json:"note,omitempty"`

	// Self declares the box HZ ITSELF IS RUNNING ON, and Name must then be
	// empty: the name comes from hz's own identity (os.Hostname, the same
	// answer the agent gives) rather than from a hostname the operator has to
	// go and look up and can mistype. Getting it wrong is not a small error —
	// a machine declared under one name and enrolled under another matches
	// nothing, and nothing says so.
	//
	// THE SERVER RESOLVES IT, never the CLI. `hz` runs wherever the operator
	// is; the gateway is where hz is. A client that sent its own hostname
	// would declare the operator's laptop.
	//
	// It does NOT weaken declare-then-enrol. A machine record is still an
	// operator's assertion — this is an operator running an operator command
	// with an admin credential. What it removes is the question hz has no
	// business asking about one box: whether the machine it is running on
	// exists.
	Self bool `json:"self,omitempty"`
}

// MachineSetReq edits a declared machine in place, so its owner can change
// without remove and re-add (which would cost the box its agent credential).
// Pointer fields, as on EnvironmentSetReq: nil leaves the field alone, a
// non-nil "" clears it — for Project, that makes the machine global. Clearing
// the note of a multi-homed machine is refused.
//
// Segments, when present, is the WHOLE new membership list (nil = unchanged,
// [] = in no segment). More than one segment needs a note, given here or
// already on the machine. Leaving a segment the machine is ADDRESSED on is
// refused — unaddress it with segments/set first — because a member entry must
// be claimed by its machine.
type MachineSetReq struct {
	Name     string    `json:"name"`
	Project  *string   `json:"project,omitempty"`
	Note     *string   `json:"note,omitempty"`
	Segments *[]string `json:"segments,omitempty"`
}

// MachineRmReq removes a machine. Confirm and Cascade mean what they mean on
// ProjectRmReq. Cascade here REVOKES the machine's agent credential: without it
// a removal is refused while one exists, because a credential naming a machine
// hz no longer declares still authenticates and nothing in the config explains
// it.
type MachineRmReq struct {
	Name    string `json:"name"`
	Cascade bool   `json:"cascade,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// SegmentResp is one declared segment: the thing a machine's segment NAME
// resolves to.
//
// IT CARRIES NO ENVIRONMENT and no version, for the reason MachineResp carries
// neither: a segment is a network, not a rung. It carries a PROJECT because a
// project's machines form the segment (docs/design/architecture.md, "Segments"), and
// the owner is what makes another project's machine on it read as a crossing.
//
// Peers on each member is DERIVED server-side rather than left to a client
// pairing members up, for the reason MachineResp derives MultiHomed: a client
// must never have to re-derive a judgement hz already makes. Hub and spoke, so
// a spoke's peers are the hub and the hub's are every spoke.
type SegmentResp struct {
	Name      string              `json:"name"`
	Project   string              `json:"project"`
	CIDR      string              `json:"cidr"`
	Interface string              `json:"interface"`
	Note      string              `json:"note,omitempty"`
	Members   []SegmentMemberResp `json:"members,omitempty"`
	// Unaddressed is every machine that names this segment and has no member
	// entry. It is not an error — it is the state `hz machine add --segment`
	// leaves — but it is the difference between a segment that is complete and
	// one that is half declared, and a client counting Members would read it
	// as the segment being smaller than it is.
	Unaddressed []string `json:"unaddressed,omitempty"`
}

// SegmentMemberResp is one machine's presence on one segment.
//
// PublicKey is the public half and only ever the public half; hz never holds
// the secret one. Empty means the box has not produced a key for this
// interface yet, which is a different state from not being a member.
type SegmentMemberResp struct {
	Machine   string   `json:"machine"`
	Address   string   `json:"address"`
	PublicKey string   `json:"publicKey,omitempty"`
	Hub       bool     `json:"hub,omitempty"`
	Endpoint  string   `json:"endpoint,omitempty"`
	Peers     []string `json:"peers,omitempty"`
}

// SegmentAddReq declares a segment. Project, CIDR and Interface are all
// required: a segment nobody owns is a network nobody is responsible for, a
// segment with no range cannot check a member address, and a segment with no
// interface has nowhere to land on the box.
//
// Members addresses machines that ALREADY name this segment. A member for a
// machine that does not is refused — membership is declared on the machine and
// addressed here, and the two must not disagree.
type SegmentAddReq struct {
	Name      string                `json:"name"`
	Project   string                `json:"project"`
	CIDR      string                `json:"cidr"`
	Interface string                `json:"interface"`
	Note      string                `json:"note,omitempty"`
	Members   []SegmentMemberAddReq `json:"members,omitempty"`
}

// SegmentMemberAddReq is one member of a segment being declared.
type SegmentMemberAddReq struct {
	Machine   string `json:"machine"`
	Address   string `json:"address"`
	PublicKey string `json:"publicKey,omitempty"`
	Hub       bool   `json:"hub,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
}

// SegmentRmReq removes a segment. Confirm and Cascade mean what they mean on
// ProjectRmReq. Cascade here DROPS the membership from every machine that names
// the segment: without it a removal is refused while one does, because a
// membership naming a segment that no longer exists is a config hz will not
// save.
type SegmentRmReq struct {
	Name    string `json:"name"`
	Cascade bool   `json:"cascade,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// SegmentSetReq changes a segment that already exists, and the memberships on
// it. Every settable field is a POINTER, and that is the contract
// EnvironmentSetReq sets: nil means "leave this alone", non-nil means "make it
// this", and a non-nil empty string clears Note.
//
// THE NAME IS NOT HERE, and that is the model rather than an omission: it is the
// identity every Machine.Segments entry resolves through, so renaming the
// segment is renaming it on every machine in it — a rewrite of records the
// operator did not name.
//
// MEMBERSHIP IS NOT HERE EITHER. Members are ADDRESSED and UNADDRESSED; a
// machine cannot be joined to the segment here, because membership is declared
// on the Machine and a second writer for it is how the two records come to
// disagree.
//
// Cascade and Confirm carry only the CIDR case: a new range can put an existing
// member address outside itself, which is a change to a record the operator did
// not name, so it blocks, cascade opts in and unaddresses them, and confirm is
// what actually writes that. A set that strands nobody writes immediately, the
// way `hz env set` does.
type SegmentSetReq struct {
	Name      string                `json:"name"`
	Project   *string               `json:"project,omitempty"`
	CIDR      *string               `json:"cidr,omitempty"`
	Interface *string               `json:"interface,omitempty"`
	Note      *string               `json:"note,omitempty"`
	Hub       *string               `json:"hub,omitempty"`
	Members   []SegmentMemberSetReq `json:"members,omitempty"`
	Unaddress []string              `json:"unaddress,omitempty"`
	Cascade   bool                  `json:"cascade,omitempty"`
	Confirm   bool                  `json:"confirm,omitempty"`
}

// SegmentMemberSetReq patches one membership. Machine says which; the rest are
// pointers so re-addressing a member does not silently drop the public key and
// the endpoint the operator did not retype.
//
// Hub is absent on purpose: it is single-valued across the segment, so it lives
// on SegmentSetReq as a machine NAME. Two members each carrying hub=true is a
// contradiction a per-member flag invites and a name cannot express.
type SegmentMemberSetReq struct {
	Machine   string  `json:"machine"`
	Address   *string `json:"address,omitempty"`
	PublicKey *string `json:"publicKey,omitempty"`
	Endpoint  *string `json:"endpoint,omitempty"`
}

// SegmentSetResp answers both halves of a set with one shape, for the reason
// RemovalResp does: a dry run and a write differ only in whether anything was
// written.
//
// OK is true only when the config actually changed. Blocked is what stands in
// the way — non-empty means nothing was written whatever Confirm said. Changes
// is one line per changed value. Strands is what cascade would unaddress.
// HubMove is the peer rewiring, present only when the hub actually moves.
type SegmentSetResp struct {
	OK      bool                `json:"ok"`
	Blocked []DependantResp     `json:"blocked,omitempty"`
	Changes []string            `json:"changes,omitempty"`
	Strands []DependantResp     `json:"strands,omitempty"`
	HubMove *SegmentHubMoveResp `json:"hubMove,omitempty"`
	Segment *SegmentResp        `json:"segment,omitempty"`
}

// SegmentHubMoveResp is what moving the hub does, carried explicitly because it
// is not a field edit: Peers is derived hub and spoke, so the hub moving rewires
// every member's peer set, and none of that shows up in a diff of the record.
type SegmentHubMoveResp struct {
	From  string                  `json:"from,omitempty"`
	To    string                  `json:"to"`
	Peers []SegmentPeerChangeResp `json:"peers,omitempty"`
}

// SegmentPeerChangeResp is one member's peer set before and after. Only members
// whose peers actually change appear.
type SegmentPeerChangeResp struct {
	Machine string   `json:"machine"`
	Before  []string `json:"before,omitempty"`
	After   []string `json:"after,omitempty"`
}

// RemovalResp answers both halves of a removal with one shape, because a dry run
// and a write differ only in whether anything was written.
//
// OK is true only when the config actually changed. Blocked is what stands in
// the way — non-empty means nothing was written whatever Confirm said. Removes
// is the whole set a confirmed run takes, target first. Feed is the feed the
// target declares and the removal would destroy: it is the one part of a project
// that `hz project add` cannot put back, so it is named before the fact.
type RemovalResp struct {
	OK      bool            `json:"ok"`
	Blocked []DependantResp `json:"blocked,omitempty"`
	Removes []DependantResp `json:"removes"`
	Feed    *FeedResp       `json:"feed,omitempty"`
}

// The import plan. These mirror the config.Import* records one-to-one; the
// planner lives in internal/config because it reads a whole config, and the
// wire shape lives here because every other client contract does.
//
// Nothing in a plan is a command. It is a proposal, every row of it carries the
// evidence it came from, and the services it cannot explain are listed as
// unassigned rather than guessed at.

// ImportMachineResp is a machine the import would declare, and why. In practice
// the gateway: hz runs on a box, and a box hz runs on that nothing declares is
// a machine missing from the model. Name only — an import proposes that the box
// exists, not where it sits on the network.
type ImportMachineResp struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ImportProjectResp is a project the import would declare, and why.
type ImportProjectResp struct {
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`
	Reason string `json:"reason"`
}

// ImportEnvironmentResp is a rung the import would declare. Name and Posture
// stay separate for the reason EnvironmentResp gives.
type ImportEnvironmentResp struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Posture string `json:"posture"`
	Reason  string `json:"reason"`
}

// ImportAssignmentResp moves one service onto one rung. Environment may be
// empty: project evidence and posture evidence are independent.
type ImportAssignmentResp struct {
	Service           string `json:"service"`
	Project           string `json:"project"`
	Environment       string `json:"environment,omitempty"`
	ProjectReason     string `json:"projectReason"`
	EnvironmentReason string `json:"environmentReason,omitempty"`
}

// ImportUnassignedResp is a service the import leaves alone, and why. Not a
// failure: a service with no project is legal and works exactly as before.
type ImportUnassignedResp struct {
	Service string `json:"service"`
	Reason  string `json:"reason"`
	Note    string `json:"note,omitempty"`
}

// ImportSignalResp is a signal that was examined and NOT used. Reported because
// silence about a signal is indistinguishable from not having looked at it.
type ImportSignalResp struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
}

// ImportPlanResp is the whole proposal.
//
// Fingerprint identifies this plan's content. An execute carries it back, so a
// config that changed between the dry run and the write is refused instead of
// silently applying a plan nobody read. ExistingProjects is the other thing a
// client cannot derive from the plan itself: it is what makes an execute need
// --merge, and saying it in the DRY RUN means the operator learns it before
// typing the flag rather than after.
type ImportPlanResp struct {
	Fingerprint      string                  `json:"fingerprint"`
	Machines         []ImportMachineResp     `json:"machines,omitempty"`
	Projects         []ImportProjectResp     `json:"projects"`
	Environments     []ImportEnvironmentResp `json:"environments"`
	Assignments      []ImportAssignmentResp  `json:"assignments"`
	Unassigned       []ImportUnassignedResp  `json:"unassigned"`
	Signals          []ImportSignalResp      `json:"signals,omitempty"`
	ExistingProjects int                     `json:"existingProjects"`
}

// ImportApplyReq writes a plan.
//
// TWO SOURCES, ONE PIPELINE. With no Plan the server recomputes its own
// proposal and writes that; Fingerprint is the one the dry run printed, and a
// config that changed since is refused rather than silently importing something
// nobody read. With a Plan the operator has EDITED the proposal — the heuristic
// cannot see a flat estate's structure and the operator can — so the file is the
// authority, and Fingerprint must be empty because a hand-edited plan is by
// definition not the one hz computed. Both paths end in the same ApplyImport.
//
// A client-supplied plan is a bigger thing to have authorised than "apply your
// own proposal", so it is validated against the config before anything is
// written: every service it names must exist, every service in the config must
// be accounted for by name, and an environment may not be spread across
// projects. See config.ImportFile.
//
// Merge is the acknowledgement that this config already has a tree and the
// import is to ADD to it — existing projects, rungs and assignments are kept.
type ImportApplyReq struct {
	Fingerprint string `json:"fingerprint"`
	Merge       bool   `json:"merge"`
	// Plan is the edited plan file. Optional; absent means "apply your own
	// proposal", which is what `hz import --execute` has always meant.
	Plan *ImportFileReq `json:"plan,omitempty"`
}

// ImportFileReq is the editable plan file on the wire: the DECISIONS only.
//
// The evidence strings the proposal carries (ImportPlanResp's Reason/Note
// fields) are deliberately absent. They are hz's account of how it reached a
// row, and the moment an operator moves that row they are a lie sitting beside
// it. They are output, not input.
type ImportFileReq struct {
	Version int `json:"version"`
	// Machines the plan declares. Additive and skipped when already declared,
	// so re-sending a plan is a no-op rather than a duplicate-name refusal.
	Machines     []ImportFileMachineReq     `json:"machines,omitempty"`
	Projects     []ImportFileProjectReq     `json:"projects"`
	Environments []ImportFileEnvironmentReq `json:"environments"`
	Assign       []ImportFilePlacementReq   `json:"assign"`
	// Unassigned names the services the plan deliberately leaves with no
	// project. Explicit rather than implied: a service the file simply does not
	// mention is refused, because an omission and a deliberate "leave this one
	// alone" would otherwise be the same file.
	Unassigned []string `json:"unassigned"`
}

// ImportFileMachineReq declares a machine. Name only: segment membership needs
// a Segment record to resolve against and an import file cannot declare one.
type ImportFileMachineReq struct {
	Name string `json:"name"`
}

// ImportFileProjectReq declares a project. Parent names another project in the
// same file.
type ImportFileProjectReq struct {
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`
}

// ImportFileEnvironmentReq declares a rung. Project is required: an environment
// belongs to exactly one project, and this field is what makes a rung shared
// across projects inexpressible.
type ImportFileEnvironmentReq struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Posture string `json:"posture"`
}

// ImportFilePlacementReq puts one service in one project, optionally on one
// rung. Environment resolves against this service's project, never globally —
// every project gets to have a "dev".
type ImportFilePlacementReq struct {
	Service     string `json:"service"`
	Project     string `json:"project"`
	Environment string `json:"environment,omitempty"`
}

// ImportApplyResp is what the write actually did, counted from the config after
// it rather than from the plan before it — under merge the two differ, because
// anything already declared is skipped.
type ImportApplyResp struct {
	OK bool `json:"ok"`
	// MachinesAdded is counted from the config after the write like every
	// other number here, so a plan that proposed a machine hz already declared
	// reports 0 rather than 1.
	MachinesAdded     int `json:"machinesAdded"`
	ProjectsAdded     int `json:"projectsAdded"`
	EnvironmentsAdded int `json:"environmentsAdded"`
	ServicesAssigned  int `json:"servicesAssigned"`
}

// IntegrationsResp mirrors config.Integrations for read/round-trip.
type IntegrationsResp struct {
	Metrics *MetricsResp `json:"metrics,omitempty"`
}

// MetricsResp reports a service's Prometheus metrics integration. Path is the
// effective path (defaulted to /metrics). Enabled is false when the service opts
// out (config Disabled) — the write path uses the same flag.
type MetricsResp struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path,omitempty"`
	Bearer  string `json:"bearer,omitempty"`
}

// Observability topology — declared hosts + Prometheus exporter jobs. These
// mirror config.HostDecl / config.Exporter one-to-one (plain data, no derived
// fields) and are read/written whole-list via /api/v1/topology.

// HostDecl is an operator-declared host beyond those hz derives from the port map.
type HostDecl struct {
	Name   string            `json:"name"`
	IP     string            `json:"ip"`
	Labels map[string]string `json:"labels,omitempty"`
}

// Exporter is a Prometheus scrape job for endpoints hz does not proxy. Mode picks
// how targets are generated: "port" (Port × Hosts, "*"=all known), "service" (one
// per non-opted-in service backend at Path), or "static" (the Targets list).
type Exporter struct {
	Job     string            `json:"job"`
	Mode    string            `json:"mode,omitempty"`
	Path    string            `json:"path,omitempty"`
	Port    int               `json:"port,omitempty"`
	Hosts   []string          `json:"hosts,omitempty"`
	Targets []string          `json:"targets,omitempty"`
	Bearer  string            `json:"bearer,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// ExporterTargetResp is one expanded exporter endpoint with its last probe
// result — the resolved view the UI renders (status chips) and the served config
// emits. Alive is status only; a dead target is still scraped.
type ExporterTargetResp struct {
	Job     string            `json:"job"`
	Address string            `json:"address"`
	Path    string            `json:"path"`            // resolved live path (or primary candidate)
	Paths   []string          `json:"paths,omitempty"` // candidate paths (>1 for multi-path rules)
	Labels  map[string]string `json:"labels,omitempty"`
	Alive   bool              `json:"alive"`
}

// TopologyResp is the read view of the observability topology: the raw declared
// hosts and exporters (for editing) plus the fully-expanded targets with status.
type TopologyResp struct {
	Hosts []HostDecl `json:"hosts"`
	// SelfHost is the reserved "@self" pseudo-host: this instance's own LAN
	// address. Not a declaration and never editable — it is here so a client
	// can show what @self resolves to beside the declared hosts.
	SelfHost         HostDecl             `json:"selfHost"`
	Exporters        []Exporter           `json:"exporters"`
	Targets          []ExporterTargetResp `json:"targets"`
	KnownHosts       []string             `json:"knownHosts"`       // all host IPs hz knows (derived + declared); the "*" population
	ScrapeExclusions []string             `json:"scrapeExclusions"` // IPs/CIDRs dropped from the scrape config (host still listed, just not scraped)
}

// HostReferenceResp is one record that resolves through a declared host via a
// "@name" reference: what kind of record it is, which one, and the value as
// the operator wrote it.
type HostReferenceResp struct {
	Kind  string `json:"kind"`  // "service backend", "port forward", "local DNS record", ...
	Owner string `json:"owner"` // service name, record name, exporter job
	Field string `json:"field"` // field within that record, e.g. "proxy.backend"
	Value string `json:"value"` // the authored value, e.g. "@nas:8080"
}

// HostOccurrenceResp is one record that carries a host's address as a LITERAL
// string. It is the same four fields as HostReferenceResp and it is a separate
// list on purpose — see HostShowResp.
type HostOccurrenceResp struct {
	Kind  string `json:"kind"`  // a reference kind, or "local interface" / "host declaration"
	Owner string `json:"owner"` // service name, record name, exporter job
	Field string `json:"field"` // field within that record, e.g. "proxy.backend"
	Value string `json:"value"` // the authored literal, e.g. "192.168.1.160:8080"

	// Ref is what `hz host adopt` would write here, e.g. "@self:8080". Empty
	// exactly when WhyNotAdoptable is set.
	Ref string `json:"ref,omitempty"`
	// WhyNotAdoptable is hz's sentence for refusing to rewrite this record —
	// the declaration sites, which are where references bottom out. Empty
	// exactly when Ref is set.
	WhyNotAdoptable string `json:"whyNotAdoptable,omitempty"`
}

// HostShowResp is one declared host and everything that points at it — the
// answer to "what breaks if I move this box", which is the question a host
// reference exists to make answerable.
//
// TWO LISTS, NEVER ONE. References are records written "@name": they FOLLOW
// the host, so `hz host set` moves them. Occurrences are records carrying the
// host's address as a plain string: they follow nothing, and they are exactly
// what breaks. Merging them would report records about to move as records
// about to break, or the reverse — so they stay apart, with separate labels,
// on every surface that shows them.
type HostShowResp struct {
	Host       HostDecl            `json:"host"`
	References []HostReferenceResp `json:"references"`

	// Occurrences is every record carrying this host's address as a literal.
	// Non-nil whenever OccurrencesKnown is true.
	Occurrences []HostOccurrenceResp `json:"occurrences"`
	// OccurrencesKnown distinguishes "nothing carries this address" from "hz
	// could not look". It is false only when the host has no address to scan
	// for — @self before hz has detected local_interface — and
	// OccurrencesUnknownWhy then says so. An empty list under a false flag
	// would be the reassuring-zero bug the reference list already has.
	OccurrencesKnown      bool   `json:"occurrencesKnown"`
	OccurrencesUnknownWhy string `json:"occurrencesUnknownWhy,omitempty"`
}

// HostAdoptRequest rewrites every literal occurrence of a host's address into a
// reference to it. DRY RUN unless Confirm is set: the listing is the product.
type HostAdoptRequest struct {
	// Name is the declared host, or "self" for this gateway's own address.
	Name string `json:"name"`
	// Confirm writes. Without it hz computes the identical plan and returns it
	// having touched nothing.
	Confirm bool `json:"confirm"`
}

// HostAdoptResp is what adoption would do, or did.
type HostAdoptResp struct {
	// Address is the literal being adopted, e.g. "192.168.1.160".
	Address string `json:"address"`
	// Ref is the spelling every adopted record receives: "@self" or "@name".
	Ref string `json:"ref"`
	// RefWhy explains the choice when both spellings were available — a
	// declared host and @self holding the same address. Empty when only one
	// candidate existed.
	RefWhy string `json:"refWhy,omitempty"`

	// Adopt is every record that would be, or was, rewritten.
	Adopt []HostOccurrenceResp `json:"adopt"`
	// Refused is every record carrying the address that hz will not rewrite,
	// each naming itself and the reason. Listed rather than dropped: a record
	// hz cannot adopt is still a record that breaks when the box moves.
	Refused []HostOccurrenceResp `json:"refused"`

	// Confirmed is whether this was a write. False means nothing was touched.
	Confirmed bool `json:"confirmed"`
	// Written is how many records were rewritten. Always 0 when Confirmed is
	// false — that is the only difference between the two runs.
	Written int `json:"written"`
}

// HostSetRequest repoints a declared host at a new address. It is the whole
// point of the indirection: one edit moves every record that references it.
type HostSetRequest struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

// ScrapeTokenResp carries the read-only Prometheus scrape token.
type ScrapeTokenResp struct {
	Token string `json:"token"`
}

// TopologyHostsRequest / TopologyExportersRequest replace the whole list
// (read-modify-write from the client), mirroring how services are edited.
type TopologyHostsRequest struct {
	Hosts []HostDecl `json:"hosts"`
}

type TopologyExportersRequest struct {
	Exporters []Exporter `json:"exporters"`
}

type TopologyScrapeExclusionsRequest struct {
	ScrapeExclusions []string `json:"scrapeExclusions"`
}

// ServiceScanMetricsRequest asks hz to discover a service's metrics path by
// probing its backend slot(s) at the standard candidate paths.
type ServiceScanMetricsRequest struct {
	Name string `json:"name"`
}

// ServiceScanSlot is the probe result for one backend slot at the chosen path.
type ServiceScanSlot struct {
	Slot    string `json:"slot,omitempty"` // "current"/"next" for blue-green; "" for single-backend
	Address string `json:"address"`
	Path    string `json:"path"`
	OK      bool   `json:"ok"`
}

// ServiceScanMetricsResp reports the discovered metrics path (first candidate a
// slot answered on) and the per-slot detail at that path.
type ServiceScanMetricsResp struct {
	Name          string            `json:"name"`
	SuggestedPath string            `json:"suggestedPath,omitempty"` // empty if nothing responded
	Candidates    []string          `json:"candidates"`              // paths tried, in order
	Slots         []ServiceScanSlot `json:"slots"`
}

// Domains

type DomainResp struct {
	Domain               string           `json:"domain"`
	ZoneName             string           `json:"zoneName"`
	ZoneHasSSL           bool             `json:"zoneHasSSL"`
	HasZone              bool             `json:"hasZone"`
	ServiceName          string           `json:"serviceName"`
	HasService           bool             `json:"hasService"`
	HasInternalDNS       bool             `json:"hasInternalDNS"`
	InternalIP           string           `json:"internalIP"`
	HasExternalDNS       bool             `json:"hasExternalDNS"`
	ExternalIP           string           `json:"externalIP"`
	ExternalIPs          []string         `json:"externalIPs,omitempty"` // All IPs for round-robin DNS
	DnsmasqResolvedIP    string           `json:"dnsmasqResolvedIP"`
	RemoteResolvedIP     string           `json:"remoteResolvedIP"`
	DnsmasqDNSMatch      bool             `json:"dnsmasqDNSMatch"`
	RemoteDNSMatch       bool             `json:"remoteDNSMatch"`
	HasProxy             bool             `json:"hasProxy"`
	ProxyBackend         string           `json:"proxyBackend"`
	InternalOnly         bool             `json:"internalOnly"`
	HasHealthCheck       bool             `json:"hasHealthCheck"`
	HealthPath           string           `json:"healthPath"`
	HasSSLCoverage       bool             `json:"hasSSLCoverage"`
	CertExists           bool             `json:"certExists"`
	CertExpiry           string           `json:"certExpiry"`
	CertDomain           string           `json:"certDomain"`
	CanEnableHTTPS       bool             `json:"canEnableHTTPS"`
	NeededSubZone        string           `json:"neededSubZone"`
	NeededSubZoneDisplay string           `json:"neededSubZoneDisplay"`
	CanRequestCert       bool             `json:"canRequestCert"`
	CanSyncDNS           bool             `json:"canSyncDNS"`
	CoveredBy            string           `json:"coveredBy,omitempty"`       // wildcard that covers this domain (e.g., "*.example.net")
	IsRedundant          bool             `json:"isRedundant"`               // SubZone is redundant with a wildcard on the same zone
	AbsorbedDomains      []AbsorbedDomain `json:"absorbedDomains,omitempty"` // for wildcards: service domains this covers
}

type AbsorbedDomain struct {
	Domain  string `json:"domain"`
	Service string `json:"service,omitempty"` // service name if bound
}

type SSLGapResp struct {
	Domain   string `json:"domain"`
	ZoneName string `json:"zoneName"`
	SubZone  string `json:"subZone"`
	Display  string `json:"display"`
	Reason   string `json:"reason"`
}

type ZoneSSLResp struct {
	ZoneName          string   `json:"zoneName"`
	SSLEnabled        bool     `json:"sslEnabled"`
	ConfiguredDomains []string `json:"configuredDomains"`
	ActualSANs        []string `json:"actualSANs"`
	CertExists        bool     `json:"certExists"`
	CertExpiry        string   `json:"certExpiry"`
	CertIssuer        string   `json:"certIssuer"`
	MissingSANs       []string `json:"missingSANs"`
	ExtraSANs         []string `json:"extraSANs"`
}

type DomainsResponse struct {
	Domains         []DomainResp  `json:"domains"`
	TotalCount      int           `json:"totalCount"`
	IntDNSCount     int           `json:"intDNSCount"`
	ExtDNSCount     int           `json:"extDNSCount"`
	HTTPSCount      int           `json:"httpsCount"`
	ProxyCount      int           `json:"proxyCount"`
	SSLGaps         []SSLGapResp  `json:"sslGaps"`
	ZoneSSLStatuses []ZoneSSLResp `json:"zoneSSLStatuses"`
}

// VPN Peers

type PeerResp struct {
	Name            string `json:"name"`
	PublicKey       string `json:"publicKey"`
	AllowedIPs      string `json:"allowedIPs"`
	Endpoint        string `json:"endpoint,omitempty"`
	LatestHandshake string `json:"latestHandshake,omitempty"`
	TransferRx      string `json:"transferRx,omitempty"`
	TransferTx      string `json:"transferTx,omitempty"`
	Online          bool   `json:"online"`
	IsAdmin         bool   `json:"isAdmin"`
	Profile         string `json:"profile"`
	// Project the client is attributed to; "" is global. Attribution only —
	// the client's config, routes and firewall rules do not depend on it.
	Project          string `json:"project"`
	MFAEnrolled      bool   `json:"mfaEnrolled"`
	MFASessionActive bool   `json:"mfaSessionActive"`
	MFASessionExpiry string `json:"mfaSessionExpiry,omitempty"`
	// Tag is "user" (a person; MFA applies) or "infra" (a machine; no MFA
	// while vpn-only). MFAExempt is why the client skips MFA right now
	// (config.MFAExemption), "" when it does not or MFA is off.
	Tag       string `json:"tag"`
	MFAExempt string `json:"mfaExempt,omitempty"`
	// Forever is whether an admin set this device to stay unlocked — shown
	// whether or not it is honoured (scope "all" does not), so the grant
	// can be seen and cleared. MFAExempt says whether it counts right now.
	Forever bool `json:"forever,omitempty"`
	// Destinations is the client's destination limit in canonical form, nil
	// when it has none (it reaches what its profile allows). An empty,
	// non-nil list: DNS and the MFA portal only.
	Destinations       []string `json:"destinations,omitempty"`
	Limited            bool     `json:"limited,omitempty"`
	DestinationsReason string   `json:"destinationsReason,omitempty"`
}

// PeerAddReq creates a VPN client. Project is optional; empty is global, and
// a named project must be declared (refused before the peer is created).
type PeerAddReq struct {
	Name     string `json:"name"`
	ExtraIPs string `json:"extraIPs"`
	Profile  string `json:"profile"`
	Project  string `json:"project,omitempty"`
}

// PeerEditReq edits a VPN client. Name, ExtraIPs and Profile are whole-value
// as they always were. Project is a pointer: nil leaves the attribution alone
// (a rename carries it), a non-nil "" makes the client global.
type PeerEditReq struct {
	PublicKey string  `json:"publicKey"`
	Name      string  `json:"name"`
	ExtraIPs  string  `json:"extraIPs"`
	Profile   string  `json:"profile"`
	Project   *string `json:"project,omitempty"`
}

// MFA types

type MFAStatusResponse struct {
	// Enrolled means a TOTP secret exists. It deliberately does NOT account
	// for passkeys — a peer may hold either factor or both, so callers
	// deciding "does this peer need to set anything up?" must check Passkeys
	// as well.
	Enrolled        bool     `json:"enrolled"`
	SessionActive   bool     `json:"sessionActive"`
	SessionExpiry   string   `json:"sessionExpiry,omitempty"`
	Durations       []string `json:"durations"`
	ProvisioningURI string   `json:"provisioningUri,omitempty"` // only during enrollment

	// UIURL is hz's UI for a peer that is through: https://hz.<domain>/app/
	// on a nested hz with a registered domain (upstream.domain — the VPN-only
	// name), else the kiosk name, https://<kiosk>/app/ — on the VPN either
	// resolves to this hz and routes to its UI (proxy.self). "" when there is
	// neither: the portal then links its own origin's /app/.
	UIURL string `json:"uiUrl"`

	Passkeys []PasskeyInfo `json:"passkeys,omitempty"`
	// PasskeysAvailable is a property of the deployment, not the peer: WebAuthn
	// needs a secure context, so it requires an https kiosk_url. When false,
	// PasskeysUnavailableReason says what to fix.
	PasskeysAvailable         bool   `json:"passkeysAvailable"`
	PasskeysUnavailableReason string `json:"passkeysUnavailableReason,omitempty"`

	// Profile is the peer's routing profile ("full-tunnel", "lan-access",
	// "vpn-only"). Surfaced because it changes which passkey *types* can work:
	// a full-tunnel peer has no internet while jailed, so cross-device
	// (phone-scans-QR) passkeys cannot reach the vendor tunnel service they
	// depend on. The portal warns rather than letting someone enroll into a
	// flow that will strand them.
	Profile    string `json:"profile,omitempty"`
	FullTunnel bool   `json:"fullTunnel,omitempty"`
}

type MFAEnrollResponse struct {
	OK              bool   `json:"ok"`
	ProvisioningURI string `json:"provisioningUri"`
	Secret          string `json:"secret"`
}

type MFAVerifyRequest struct {
	Code     string `json:"code"`
	Duration string `json:"duration"` // "2h", "4h", "8h", "forever"
}

// PasskeyBeginResponse starts a WebAuthn ceremony. Options is the library's
// own JSON, passed to navigator.credentials verbatim — the challenge inside it
// must not be reshaped.
type PasskeyBeginResponse struct {
	OK         bool            `json:"ok"`
	CeremonyID string          `json:"ceremonyId"`
	Options    json.RawMessage `json:"options"`
}

// PasskeyFinishRequest completes either ceremony. Credential is the raw
// navigator.credentials result; Duration applies to assertion only.
type PasskeyFinishRequest struct {
	CeremonyID string          `json:"ceremonyId"`
	Credential json.RawMessage `json:"credential"`
	Label      string          `json:"label,omitempty"`    // register only
	Duration   string          `json:"duration,omitempty"` // assert only (peer portal)
	// PendingID ties an account login assertion to its password step. Peer
	// ceremonies leave it empty; they are authorised by source IP instead.
	PendingID string `json:"pendingId,omitempty"`
}

// PasskeyInfo is one enrolled credential, for display and deletion.
type PasskeyInfo struct {
	Label        string `json:"label"`
	CredentialID string `json:"credentialId"`
	AddedAt      int64  `json:"addedAt,omitempty"`
	CloneWarning bool   `json:"cloneWarning,omitempty"`
}

type MFAVerifyResponse struct {
	OK     bool   `json:"ok"`
	Expiry string `json:"expiry,omitempty"`
}

// PeerDestinationsPath sets or clears a VPN client's destination limit (admin only).
const PeerDestinationsPath = "/api/v1/vpn/peers/destinations"

// PeerDestinationsReq sets a VPN client's destination limit: it reaches only
// Allow (narrower than its profile, never wider), plus DNS and the MFA portal.
// Entries: an address or network ("192.168.1.20", "192.168.1.0/24"), one port
// ("tcp:192.168.1.20:22", "udp:..."), "hz" (hz's own port), or
// "service:<name>" (an HAProxy service). Clear removes the limit; Allow and
// Reason are then ignored. Reason is required to set one.
type PeerDestinationsReq struct {
	Name   string   `json:"name"`
	Allow  []string `json:"allow"`
	Reason string   `json:"reason,omitempty"`
	Clear  bool     `json:"clear,omitempty"`
}

// MFAForeverPath sets or clears a device's forever grant (admin only).
const MFAForeverPath = "/api/v1/mfa/forever"

// MFAForeverReq sets (On) or clears a VPN client's forever grant: the device
// stays unlocked, with no MFA, while scope is admins-exempt. Reason is
// required to set one.
type MFAForeverReq struct {
	Name   string `json:"name"`
	On     bool   `json:"on"`
	Reason string `json:"reason,omitempty"`
}

// PeerTagReq tags a VPN client "user" (a person; MFA applies) or "infra" (a
// machine; exempt from MFA while vpn-only). Reason is required for infra.
type PeerTagReq struct {
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	Reason string `json:"reason,omitempty"`
}

// MFAExemptResp is one VPN client that is NOT jailed right now, and why:
// "upstream", "infra", "exception", "admin", "forever" or "session".
// Reason/SetBy/SetAt carry the record behind an infra tag, an exception or a
// forever device.
type MFAExemptResp struct {
	Name   string `json:"name"`
	Why    string `json:"why"`
	Reason string `json:"reason,omitempty"`
	SetBy  string `json:"setBy,omitempty"`
	SetAt  string `json:"setAt,omitempty"`
}

// MFAExceptionResp is a live, time-limited bypass — the only kind "all" scope
// permits.
type MFAExceptionResp struct {
	Name      string `json:"name"`
	Expires   string `json:"expires"`
	Reason    string `json:"reason"`
	GrantedBy string `json:"grantedBy,omitempty"`
}

type MFASettingsResponse struct {
	Enabled   bool     `json:"enabled"`
	Durations []string `json:"durations"`
	// Scope is "admins-exempt" (default) or "all". "all" removes the standing
	// admin bypass, which PCI DSS 8.5.1 requires.
	Scope string `json:"scope"`
	// AdminsWithoutFactor are VPN admins holding neither a TOTP secret nor a
	// passkey. In "all" scope they are jailed like anyone else; the UI warns
	// before the switch rather than after.
	AdminsWithoutFactor []string           `json:"adminsWithoutFactor,omitempty"`
	Exceptions          []MFAExceptionResp `json:"exceptions,omitempty"`
	// Exempt is every VPN client that skips MFA right now, and why — the
	// report the owner reasons about (2026-11-07). Persons with a live session
	// are listed too: "session" is how the jail is passed, not a bypass, but
	// "forever" (a device an admin set to stay unlocked) is standing and
	// belongs in the same view.
	Exempt []MFAExemptResp `json:"exempt,omitempty"`
	// InfraInactive are clients tagged infra whose profile is no longer
	// vpn-only: the tag is kept and NOT honoured; they are jailed.
	InfraInactive []string `json:"infraInactive,omitempty"`

	// Inactivity re-jailing. Zero means off; the floor is the smallest
	// non-zero value the API accepts, and the form needs it to say so rather
	// than letting someone discover it by being refused.
	InactivityMinutes int `json:"inactivityMinutes,omitempty"`
	InactivityFloor   int `json:"inactivityFloor,omitempty"`
}

type AddPeerResponse struct {
	OK     bool   `json:"ok"`
	Config string `json:"config"`
	QRCode string `json:"qrCode"`
	// PublicKey is the new client's public key — what delete takes, so a flow
	// that must undo the add (the nested-instance declaration) can.
	PublicKey string `json:"publicKey,omitempty"`
	// ParentURL is set for an `upstream` client only: the address the nested
	// hz reaches this hz's API on — the one the upstream rules admit.
	ParentURL string `json:"parentUrl,omitempty"`
}

type PeerConfigResponse struct {
	OK     bool   `json:"ok"`
	Config string `json:"config"`
	QRCode string `json:"qrCode"`
}

// RekeyPeerReq: Share asks for a share link (an unauthenticated kiosk URL
// serving the new config, private key included). Off unless asked.
type RekeyPeerReq struct {
	PublicKey string `json:"publicKey"`
	Share     bool   `json:"share,omitempty"`
	// RevokeNow replaces the key at once: the device is cut off until it
	// imports the new config. For a key that is in someone else's hands.
	// Otherwise the new key is staged and takes over on its first connection,
	// and the old key works until then, so a device re-keyed through its own
	// tunnel still receives the config.
	RevokeNow bool `json:"revokeNow,omitempty"`
}

// RekeyPeerResponse: ShareToken and ShareURL are set only when the request
// asked for a share link.
type RekeyPeerResponse struct {
	OK     bool   `json:"ok"`
	Config string `json:"config"`
	QRCode string `json:"qrCode"`
	// Staged: the new key waits for its first connection (until ExpiresAt,
	// RFC 3339); the old key still works. False when RevokeNow replaced it.
	Staged     bool   `json:"staged"`
	ExpiresAt  string `json:"expiresAt,omitempty"`
	ShareToken string `json:"shareToken,omitempty"`
	ShareURL   string `json:"shareURL,omitempty"`
}

type ConfigShareResp struct {
	Token    string `json:"token"`
	URL      string `json:"url"`
	PeerName string `json:"peerName"`
}

// Invites

//
// A VPN invite is a single-use link. The invitee's BROWSER generates the
// WireGuard keypair and sends only the public key; hz never receives, stores or
// returns a private key on this path. No type below has a field for one —
// internal/server/invites_test.go pins that by field list.
//
// hz keeps only the token's sha256, so the link is shown once, at create.

// InviteResp is an outstanding invite, as the list shows it: no token, no link.
type InviteResp struct {
	// ID is a prefix of the token's sha256 — what delete takes.
	ID        string `json:"id"`
	Name      string `json:"name"`    // "" = the invitee names the device
	Profile   string `json:"profile"` // vpn-only, lan-access or full-tunnel
	User      string `json:"user"`    // "" = no owning account
	ExpiresAt string `json:"expiresAt"`
}

// CreateInviteReq is POST /api/v1/vpn/invites/create. Every field is optional.
type CreateInviteReq struct {
	Name    string `json:"name,omitempty"`
	Profile string `json:"profile,omitempty"` // default vpn-only
	User    string `json:"user,omitempty"`    // an account on this hz
	// ExpiresSeconds defaults to 24h; at most 7 days.
	ExpiresSeconds int64 `json:"expiresSeconds,omitempty"`
}

// CreateInviteResponse carries the link ONCE. hz keeps only its sha256.
type CreateInviteResponse struct {
	OK        bool   `json:"ok"`
	URL       string `json:"url"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Profile   string `json:"profile"`
	User      string `json:"user"`
	ExpiresAt string `json:"expiresAt"`
}

// DeleteInviteReq is POST /api/v1/vpn/invites/delete.
type DeleteInviteReq struct {
	ID string `json:"id"`
}

// InviteCheckReq is POST /api/v1/vpn/invite/check (no session: the token is
// the credential). Kiosk vhost only.
type InviteCheckReq struct {
	Token string `json:"token"`
}

// InviteCheckResp says whether the token can still be redeemed, and what it
// will make. Nothing is consumed.
type InviteCheckResp struct {
	Valid     bool   `json:"valid"`
	Name      string `json:"name"`
	Profile   string `json:"profile"`
	ExpiresAt string `json:"expiresAt"`
}

// InviteRedeemReq is POST /api/v1/vpn/invite/redeem: the token and the PUBLIC
// key the browser generated. Name is used only when the invite carries none.
type InviteRedeemReq struct {
	Token     string `json:"token"`
	PublicKey string `json:"publicKey"`
	Name      string `json:"name,omitempty"`
}

// InviteRedeemResp is the client config with InvitePrivateKeyPlaceholder where
// the private key goes. The browser substitutes its own key; hz never had it.
type InviteRedeemResp struct {
	OK        bool   `json:"ok"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	PublicKey string `json:"publicKey"`
	Config    string `json:"config"`
	// UIURL is where the device goes once connected and through MFA — the
	// same address the MFA portal's "Open hz" links (MFAStatusResponse.UIURL).
	// "" when this hz has neither a domain nor a kiosk_url.
	UIURL string `json:"uiUrl,omitempty"`
}

// SelfRekeyStatusResp answers GET /api/v1/vpn/self/rekey: which VPN client the
// request came through (by its tunnel address), and any re-key staged for it.
// Name is "" when the request did not come through a VPN client.
type SelfRekeyStatusResp struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	// PublicKey is the client's current key: once it equals a key the device
	// staged, the swap is done.
	PublicKey string `json:"publicKey,omitempty"`
	// Owner is the username that owns the client, "" when nobody does (then
	// any account's authenticator code is accepted).
	Owner   string            `json:"owner,omitempty"`
	Pending *SelfRekeyPending `json:"pending,omitempty"`
}

// SelfRekeyPending is a staged key: it takes the client's place on its first
// handshake, or is dropped at ExpiresAt and the current key stays.
type SelfRekeyPending struct {
	PublicKey string `json:"publicKey"`
	By        string `json:"by"`
	ExpiresAt string `json:"expiresAt"` // RFC 3339
}

// SelfRekeyReq stages a new key for the VPN client the request comes through.
// Code is a current authenticator code of Username, who must own the client
// (or any account, when nobody owns it): the tunnel alone is not enough, as
// whoever stole the old key holds the tunnel too.
type SelfRekeyReq struct {
	PublicKey string `json:"publicKey"`
	Username  string `json:"username"`
	Code      string `json:"code"`
}

// SelfRekeyResp: Config is the client's config with InvitePrivateKeyPlaceholder
// where the private key goes, for a device that made its key in the browser.
type SelfRekeyResp struct {
	OK      bool             `json:"ok"`
	Name    string           `json:"name"`
	Address string           `json:"address"`
	Pending SelfRekeyPending `json:"pending"`
	Config  string           `json:"config"`
}

// InvitePrivateKeyPlaceholder stands in the redeemed config's PrivateKey line.
const InvitePrivateKeyPlaceholder = "<PRIVATE_KEY_FROM_THIS_DEVICE>"

// Zones

type ZoneResp struct {
	Name         string   `json:"name"`
	ZoneID       string   `json:"zoneId"`
	SSLEnabled   bool     `json:"sslEnabled"`
	SSLEmail     string   `json:"sslEmail,omitempty"`
	SubZones     []string `json:"subZones"`
	ProviderType string   `json:"providerType,omitempty"`
	// PendingDeletions is how many retractions this zone is still waiting on.
	// Surfaced on the zone list so a stuck deletion is visible without opening
	// the zone and hitting the provider.
	PendingDeletions int `json:"pendingDeletions,omitempty"`
}

// Settings

type HAProxyResp struct {
	Running      bool   `json:"running"`
	ConfigExists bool   `json:"configExists"`
	Version      string `json:"version"`
	Enabled      bool   `json:"enabled"`
	HTTPPort     int    `json:"httpPort"`
	HTTPSPort    int    `json:"httpsPort"`
}

type SSLResp struct {
	Enabled        bool   `json:"enabled"`
	CertDir        string `json:"certDir"`
	HAProxyCertDir string `json:"haproxyCertDir"`
}

type CheckStatusResp struct {
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Target    string    `json:"target"`
	Status    string    `json:"status"`
	LastCheck time.Time `json:"last_check"`
	LastError string    `json:"last_error,omitempty"`
	Interval  int       `json:"interval"`
	Enabled   bool      `json:"enabled"`
	AutoGen   bool      `json:"auto_gen"`
	// Project the check is attributed to; "" is global. DERIVED at response
	// time for a svc:* check (its service's project), stored for a standalone
	// check (ServiceCheck.Project). Other generated checks are global.
	Project string `json:"project"`
	// Vantage names the remote hz-probe agent this result came from. Empty
	// means the check ran on hz itself.
	Vantage string `json:"vantage,omitempty"`
}

// CheckAddReq declares a standalone check. Project is optional; empty is
// global, and a named project must be declared.
type CheckAddReq struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Target   string `json:"target"`
	Interval int    `json:"interval"`
	Project  string `json:"project,omitempty"`
}

// RemoteProbeResp is one configured outside-in vantage, plus what hz has
// learned by polling it.
//
// The token is never returned. HasToken says one is set; that is everything
// the UI needs to render, and returning the credential would put it in every
// browser cache and screenshot that ever touches this page.
type RemoteProbeResp struct {
	Name string `json:"name"`

	// Mode is "push" (the agent reports in) or "pull" (hz dials it). Push
	// vantages have no URL and no pin, because nothing dials them.
	Mode string `json:"mode"`

	URL       string   `json:"url"`
	Enabled   bool     `json:"enabled"`
	Poll      int      `json:"poll"`
	Probe     int      `json:"probe"`
	Timeout   int      `json:"timeout"`
	Resolvers []string `json:"resolvers,omitempty"`
	PinSHA256 string   `json:"pinSha256,omitempty"`
	HasToken  bool     `json:"hasToken"`

	// The vantage's ntfy alert channel, write-only like the token: whether
	// each part is set, never what it is.
	HasNtfyURL   bool `json:"hasNtfyUrl"`
	HasNtfyToken bool `json:"hasNtfyToken"`

	// Live state from the poll loop.
	Reachable    bool      `json:"reachable"`
	Polled       bool      `json:"polled"` // false = configured but never polled yet
	LastPoll     time.Time `json:"lastPoll"`
	LastGood     time.Time `json:"lastGood"`
	LastError    string    `json:"lastError,omitempty"`
	AgentVantage string    `json:"agentVantage,omitempty"`
	AgentVersion string    `json:"agentVersion,omitempty"`
	// ExpectedAgentVersion is the build hz holds; Outdated says the agent is
	// not running it. A vantage quietly on an old build is the kind of thing
	// nobody finds until they are debugging something else.
	ExpectedAgentVersion string `json:"expectedAgentVersion,omitempty"`
	AgentOutdated        bool   `json:"agentOutdated"`
	TargetsVersion       string `json:"targetsVersion,omitempty"`
	TargetCount          int    `json:"targetCount"`
	CheckCount           int    `json:"checkCount"` // check rows this vantage contributes
}

// RemoteProbeRequest adds or edits a vantage.
//
// On edit, an empty Token keeps the stored one — so an operator can change a
// URL or a poll interval without re-typing a credential the UI never showed
// them.
type RemoteProbeRequest struct {
	Name      string   `json:"name"`
	Mode      string   `json:"mode,omitempty"`
	URL       string   `json:"url"`
	Token     string   `json:"token,omitempty"`
	Enabled   bool     `json:"enabled"`
	Poll      int      `json:"poll,omitempty"`
	Probe     int      `json:"probe,omitempty"`
	Timeout   int      `json:"timeout,omitempty"`
	Resolvers []string `json:"resolvers,omitempty"`
	PinSHA256 string   `json:"pinSha256,omitempty"`

	// NtfyURL and NtfyToken are the vantage's alert channel, handed to it in
	// its push reply. Write-only like Token: empty on edit keeps the stored
	// value, and only ClearNtfyURL / ClearNtfyToken remove one.
	NtfyURL        string `json:"ntfyUrl,omitempty"`
	NtfyToken      string `json:"ntfyToken,omitempty"`
	ClearNtfyURL   bool   `json:"clearNtfyUrl,omitempty"`
	ClearNtfyToken bool   `json:"clearNtfyToken,omitempty"`

	// Rename targets an existing entry by its old name, so editing the name
	// is an edit rather than a delete plus an add.
	OldName string `json:"oldName,omitempty"`
}

// RemoteProbeTestResp is one trial poll, run before saving.
type RemoteProbeTestResp struct {
	OK             bool   `json:"ok"`
	Error          string `json:"error,omitempty"`
	LatencyMS      int64  `json:"latencyMs"`
	AgentVantage   string `json:"agentVantage,omitempty"`
	AgentVersion   string `json:"agentVersion,omitempty"`
	TargetsVersion string `json:"targetsVersion,omitempty"`
	TargetCount    int    `json:"targetCount"`
	WantTargets    bool   `json:"wantTargets"`

	// The certificate the agent presented, when the test ran without a pin.
	// CertTrusted false means it did not chain to a public CA — the normal
	// case for a self-signed agent, and exactly when pinning is the answer.
	// Nothing is pinned until the operator saves the fingerprint.
	CertSHA256   string `json:"certSha256,omitempty"`
	CertTrusted  bool   `json:"certTrusted"`
	CertSubject  string `json:"certSubject,omitempty"`
	CertNotAfter string `json:"certNotAfter,omitempty"`
}

// RemoteProbeTokenResp is a freshly minted vantage token.
//
// hz generates it rather than the agent, so the install command can carry it
// and the operator never copies a credential back by hand.
type RemoteProbeTokenResp struct {
	Token string `json:"token"`

	// InstallBase is the origin the install command must point at. The
	// install routes are served on the public-facing (kiosk) hostname, not
	// the admin one the operator is looking at — so the UI cannot build this
	// URL from its own location without sending people to a 404.
	InstallBase string `json:"installBase"`
}

// ObservedPortsResp is what is actually listening on a host, as opposed to
// what hz has been configured to believe.
//
// The two differ, and the gap is not cosmetic: the allocator suggested a port
// a neighbouring daemon already held, and the service that took the advice
// failed to bind. Open is what answered a connection; Unreserved is the
// subset hz had no record of, which is the interesting part.
type ObservedPortsResp struct {
	Host       string `json:"host"`
	From       int    `json:"from"`
	To         int    `json:"to"`
	Open       []int  `json:"open"`
	Unreserved []int  `json:"unreserved"`

	// Scanned is false when hz could not probe — the answer is then "hz does
	// not know", which must not be read as "nothing is listening".
	Scanned bool   `json:"scanned"`
	Note    string `json:"note,omitempty"`
}

type ConfigResp struct {
	PublicIP            string   `json:"publicIP"`
	PublicIPOverride    string   `json:"publicIPOverride,omitempty"`
	PublicIPLastChecked int64    `json:"publicIPLastChecked,omitempty"` // unix seconds; 0 = never
	PublicIPStale       bool     `json:"publicIPStale"`
	PublicIPMaxAge      int      `json:"publicIPMaxAge"` // staleness threshold, seconds
	LocalInterface      string   `json:"localInterface"`
	DnsmasqEnabled      bool     `json:"dnsmasqEnabled"`
	VPNAdmins           []string `json:"vpnAdmins"`
}

type SettingsResponse struct {
	Zones   []ZoneResp        `json:"zones"`
	HAProxy HAProxyResp       `json:"haproxy"`
	SSL     SSLResp           `json:"ssl"`
	Checks  []CheckStatusResp `json:"checks"`
	Config  ConfigResp        `json:"config"`
}

// PublicIPOverrideRequest sets or clears the host's manual public-IP override.
// Empty Override clears the override (returns to auto-detection).
type PublicIPOverrideRequest struct {
	Override string `json:"override"`
}

// PublicIPStatusResponse summarizes the host's current public-IP state.
// Error is set when an immediate refresh attempt failed; the cached PublicIP
// remains usable (subject to PublicIPStale).
type PublicIPStatusResponse struct {
	PublicIP            string `json:"publicIP"`
	PublicIPOverride    string `json:"publicIPOverride,omitempty"`
	PublicIPLastChecked int64  `json:"publicIPLastChecked,omitempty"`
	PublicIPStale       bool   `json:"publicIPStale"`
	PublicIPMaxAge      int    `json:"publicIPMaxAge"`
	Error               string `json:"error,omitempty"`
}

// HAProxy config preview

type HAProxyConfigPreview struct {
	Config string `json:"config"`
}

// Auth

type AuthStatusResponse struct {
	Authenticated bool   `json:"authenticated"`
	Method        string `json:"method,omitempty"`

	// Populated when the caller is a real account rather than the shared
	// token or a VPN peer.
	Username string `json:"username,omitempty"`
	Role     string `json:"role,omitempty"`

	// True while no account exists, so the login page can offer to create the
	// first one instead of asking for a password nobody has set.
	NeedsBootstrap bool `json:"needsBootstrap,omitempty"`
	// True when local accounts are usable at all; false if the store failed
	// to open, in which case the UI must not offer a login it cannot honour.
	UsersAvailable bool `json:"usersAvailable,omitempty"`
	// OTPRequired is set when the request presented an API token marked as
	// needing a one-time code and did not carry one. Reported here so a script
	// can say what to do once, instead of every command failing with a bare
	// 401 that names no cause.
	OTPRequired bool `json:"otpRequired,omitempty"`

	// Multi-instance HA — populated when this instance is part of a fleet.
	PeerID        string `json:"peerId,omitempty"`        // local instance identity
	ConfigPrimary bool   `json:"configPrimary,omitempty"` // true if this instance is the config primary
	PrimaryID     string `json:"primaryId,omitempty"`     // peer id of the config primary (when this instance is non-primary)
}

type LoginRequest struct {
	Token string `json:"token"`

	// Local account credentials. A request carries either these or a token,
	// never both.
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type LoginResponse struct {
	OK       bool   `json:"ok"`
	Invite   bool   `json:"invite,omitempty"`
	Redirect string `json:"redirect,omitempty"`

	// The password was right but the account has a second factor. Not an
	// error: the caller continues with pendingId rather than starting over.
	MFARequired bool   `json:"mfaRequired,omitempty"`
	PendingID   string `json:"pendingId,omitempty"`
	// Which factors this account can finish with, so the UI offers what
	// exists instead of a code box for someone who only has a passkey.
	Factors []string `json:"factors,omitempty"`

	// The password was right but has expired and must be changed before a
	// session is issued. Continues with pendingId, like the MFA step.
	PasswordExpired bool `json:"passwordExpired,omitempty"`
}

// Users

type User struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email,omitempty"`
	Role      string `json:"role"`
	Disabled  bool   `json:"disabled,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	LastLogin string `json:"lastLogin,omitempty"`
}

type UsersResponse struct {
	Users []User `json:"users"`
	// Whether at least one account can log in, which is what makes turning
	// off the shared admin token survivable.
	CanDisableAdminToken bool `json:"canDisableAdminToken"`
}

type CreateUserRequest struct {
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role,omitempty"`
	Password string `json:"password,omitempty"`
}

type SetPasswordRequest struct {
	UserID          string `json:"userId,omitempty"`
	CurrentPassword string `json:"currentPassword,omitempty"`
	Password        string `json:"password"`
}

type DisableUserRequest struct {
	UserID   string `json:"userId"`
	Disabled bool   `json:"disabled"`
}

// Account second factors

type AccountTOTPEnrollResponse struct {
	ProvisioningURI string `json:"provisioningUri"`
	Secret          string `json:"secret"`
}

type AccountTOTPConfirmRequest struct {
	Code string `json:"code"`
}

type AccountFactor struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Label        string `json:"label,omitempty"`
	CreatedAt    string `json:"createdAt,omitempty"`
	LastUsed     string `json:"lastUsed,omitempty"`
	CloneWarning bool   `json:"cloneWarning,omitempty"`
}

type AccountFactorsResponse struct {
	Factors           []AccountFactor `json:"factors"`
	PasskeysAvailable bool            `json:"passkeysAvailable"`
	// Why passkeys cannot be offered, when they cannot. Shown verbatim: the
	// cause is always a config problem the operator can fix.
	PasskeysUnavailableReason string `json:"passkeysUnavailableReason,omitempty"`
}

// LoginFactorRequest completes a login that stopped for a second factor.
type LoginFactorRequest struct {
	PendingID string `json:"pendingId"`
	Code      string `json:"code,omitempty"`
}

type AccountPolicyResponse struct {
	IdleMinutes        int `json:"idleMinutes"`
	MaxFailedAttempts  int `json:"maxFailedAttempts"`
	LockoutMinutes     int `json:"lockoutMinutes"`
	PasswordMaxAgeDays int `json:"passwordMaxAgeDays"`
	PasswordHistory    int `json:"passwordHistory"`
	// Read-only: the floor is compiled in, not configurable, and the form
	// needs it to tell people what to type.
	MinPasswordLength int `json:"minPasswordLength,omitempty"`
}

// Local DNS

type LocalDNSRecord struct {
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Wildcard bool   `json:"wildcard,omitempty"`
	Comment  string `json:"comment,omitempty"`
	// ShadowsDerived is the address a service would otherwise resolve to,
	// when this record overrides one. Empty when it does not.
	ShadowsDerived string `json:"shadowsDerived,omitempty"`
}

// LocalDNSDerived is one name a service makes hz answer.
type LocalDNSDerived struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
	// Service is the service the name comes from.
	Service string `json:"service"`
	// Ports the service uses: backend, both blue-green slots, HAProxy.
	Ports []ServicePort `json:"ports"`
}

// ServicePort is one port a service uses.
type ServicePort struct {
	Port int `json:"port"`
	// Label is "backend", "slot a (current)", "slot b (next)", "http" or "https".
	Label string `json:"label"`
}

type LocalDNSResponse struct {
	Records []LocalDNSRecord `json:"records"`
	// Derived are the records hz generates from services, shown so the page
	// can present everything the resolver answers rather than half of it.
	// Sorted by IP, then name.
	Derived []LocalDNSDerived `json:"derived,omitempty"`
	// Enabled is false when dnsmasq is off, in which case records are stored
	// and served the moment it is turned on.
	Enabled  bool   `json:"enabled"`
	ServedAt string `json:"servedAt,omitempty"`
}

// Deploy

type DeploySlotStatus struct {
	Slot    string `json:"slot"`
	Backend string `json:"backend"`
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
}

type DeployStatus struct {
	Service            string           `json:"service"`
	Domain             string           `json:"domain"`
	Domains            []string         `json:"domains,omitempty"`
	ActiveSlot         string           `json:"active_slot"`
	Balance            string           `json:"balance"`
	HealthCheck        string           `json:"health_check"`
	Current            DeploySlotStatus `json:"current"`
	Next               DeploySlotStatus `json:"next"`
	MaintenancePageMD5 string           `json:"maintenance_page_md5,omitempty"`
}

type DeployStateChangeResponse struct {
	Status string `json:"status"`
	Server string `json:"server"`
	State  string `json:"state"`
}

// Service mutations

type ServiceRequest struct {
	OriginalName string                      `json:"originalName,omitempty"`
	Name         string                      `json:"name"`
	Domains      []string                    `json:"domains"`
	InternalDNS  *ServiceRequestInternalDNS  `json:"internalDNS,omitempty"`
	ExternalDNS  *ServiceRequestExternalDNS  `json:"externalDNS,omitempty"`
	Proxy        *ServiceRequestProxy        `json:"proxy,omitempty"`
	Integrations *ServiceRequestIntegrations `json:"integrations,omitempty"`

	Dormant       bool   `json:"dormant,omitempty"`
	DormantReason string `json:"dormantReason,omitempty"`

	// Project and Environment place the service in the project tree.
	//
	// POINTERS, and the only pointers-to-string on this request, because absent
	// and empty mean different things here and mean them on the path every other
	// client already uses. nil is "leave the assignment alone"; a non-nil "" is
	// "take it out of the tree". A plain string could not tell those apart, and
	// the web UI does not send these at all — so a full-replace field would have
	// quietly unassigned every service anybody edited from the UI. Clearing is a
	// real operation (`hz service unassign`), so it has to be sayable.
	//
	// Both are checked against the declared tree BEFORE anything is written:
	// declare, then assign. An environment without a project is refused, and a
	// project with no environment is fine — plenty of services are not on a
	// ladder.
	Project     *string `json:"project,omitempty"`
	Environment *string `json:"environment,omitempty"`

	// Forwards: full-replace like the other fields, so every edit client must
	// round-trip them or the edit removes the service's port forwards.
	Forwards []ServiceForward `json:"forwards,omitempty"`
}

// ServiceAssignReq moves one service in the project tree, or — with both
// placement fields empty — takes it out of it.
//
// WHOLE-VALUE, not a patch, and deliberately not ServiceRequest. Where a service
// sits is one fact with two halves: a rung only means anything under a project,
// so there is no useful "change the environment and leave the project alone".
// That makes clearing expressible without a pointer, which EnvironmentSetReq
// needed and this does not.
//
// Its own request rather than /services/edit because that path is full-replace
// across domains, proxy, DNS and forwards: an assign that had to round-trip a
// whole service could drop a port forward somebody else added between the read
// and the write. Moving a service between rungs has no business touching any of
// that.
type ServiceAssignReq struct {
	// Service is the name of the service to place.
	Service string `json:"service"`
	// Project is the project it joins. Empty (with Environment empty) unassigns.
	Project string `json:"project,omitempty"`
	// Environment is the rung within that project. Optional: a service can be in
	// a project and on no rung. Naming one with no project is refused.
	Environment string `json:"environment,omitempty"`
}

// ServiceAssignResp is the placement as hz now holds it, so a write answers with
// the record rather than an echo of the request.
type ServiceAssignResp struct {
	Service     string `json:"service"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// ServiceRequestIntegrations carries per-service observability integrations from
// the write path (API / hz / UI). Full-replace semantics like Proxy/DNS: an edit
// that omits this clears it.
type ServiceRequestIntegrations struct {
	Metrics *ServiceRequestMetrics `json:"metrics,omitempty"`
}

// ServiceRequestMetrics enables Prometheus metrics discovery for a service.
// Enabled=false clears the integration. Path defaults to /metrics server-side.
// Bearer is optional (non-network-isolated endpoints).
type ServiceRequestMetrics struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path,omitempty"`
	Bearer  string `json:"bearer,omitempty"`
}

type ServiceRequestInternalDNS struct {
	IP string `json:"ip"`
}

type ServiceRequestExternalDNS struct {
	IP  string   `json:"ip"`
	IPs []string `json:"ips,omitempty"` // Multiple IPs for round-robin DNS
	TTL int      `json:"ttl"`
}

type ServiceRequestProxy struct {
	Backend      string                     `json:"backend"`
	StaticRoot   string                     `json:"staticRoot,omitempty"` // absolute dir served as static files (mutually exclusive with backend)
	Static       bool                       `json:"static,omitempty"`     // request static serving; if StaticRoot is empty the server assigns an hz-managed default path
	Self         bool                       `json:"self,omitempty"`       // route to this hz instance's own admin UI
	SPA          bool                       `json:"spa,omitempty"`        // static only: serve index.html for unknown non-asset paths
	HealthCheck  *ServiceRequestHealthCheck `json:"healthCheck,omitempty"`
	InternalOnly bool                       `json:"internalOnly"`
	Deploy       *ServiceRequestDeploy      `json:"deploy,omitempty"`
	Timeouts     *ServiceRequestTimeouts    `json:"timeouts,omitempty"`
	BackendProto string                     `json:"backendProto,omitempty"` // "" = HTTP/1.1, "h2" = cleartext HTTP/2, "https" = HTTP/1.1 over TLS, backend cert NOT verified
	PublicPaths  []string                   `json:"publicPaths,omitempty"`  // path prefixes exempt from internalOnly
}

// ServiceRequestTimeouts carries per-backend HAProxy timeout overrides
// (seconds) from the service editor. Zero/omitted = inherit defaults.
type ServiceRequestTimeouts struct {
	ConnectSeconds int `json:"connectSeconds,omitempty"`
	ServerSeconds  int `json:"serverSeconds,omitempty"`
	TunnelSeconds  int `json:"tunnelSeconds,omitempty"`
}

type ServiceRequestDeploy struct {
	NextBackend string `json:"nextBackend"`
	Balance     string `json:"balance,omitempty"` // "first" or "roundrobin"
}

type ServiceRequestHealthCheck struct {
	Path string `json:"path"`
}

// IP Ban types

type BanRequest struct {
	IP      string `json:"ip"`
	Timeout int    `json:"timeout,omitempty"` // seconds, 0 = permanent
	Reason  string `json:"reason,omitempty"`
	// Project attributes the ban (admin path, /api/v1/bans/add, only); empty
	// is global. Enforcement is gateway-wide whatever it says. The service
	// token path (/api/ban/ban) ignores it: a service's ban is global and
	// names the service in BanEntry.Service.
	Project string `json:"project,omitempty"`
}

// TokenRollResponse is POST /api/token/roll's answer: the service's new
// token. The one the request carried no longer works.
type TokenRollResponse struct {
	Service string `json:"service"`
	Token   string `json:"token"`
}

type UnbanRequest struct {
	IP string `json:"ip"`
}

type BanEntry struct {
	IP        string `json:"ip"`
	Timeout   int    `json:"timeout,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Service   string `json:"service,omitempty"`
	// Project the ban is attributed to; "" is global. Attribution only.
	Project string `json:"project"`
}

type BanListResponse struct {
	Bans []BanEntry `json:"bans"`
}

// DNS sync

type DNSSyncResponse struct {
	OK      bool `json:"ok"`
	Changed bool `json:"changed"`
}

// DNS record management

type DNSRecordResp struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
	// Owner is who authored this record: "derived" (a service publishes it),
	// "declared" (Zone.Records), "instance" (Zone.Records, owned by a nested
	// hz instance — see Instance), "observed" (live but not hz's), or
	// "tombstoned" (hz's, pending retraction). Replaces an earlier `managed`
	// bool that was computed from Zone.Records alone and so reported every
	// service-derived record as un-owned.
	Owner string `json:"owner"`
	// Note is the declared record's note, when Owner is "declared".
	Note string `json:"note,omitempty"`
	// Instance is the hz instance that owns the record, when Owner is
	// "instance": the parent publishes it for that nested hz, inside its DNS
	// grant. Read-only here — narrow or revoke the grant to remove it.
	Instance string `json:"instance,omitempty"`
}

// DNSTombstoneResp is a deletion hz has been told to make and not yet confirmed
// gone at the provider. Surfaced so a retraction that keeps failing is visible
// rather than silently retrying forever.
type DNSTombstoneResp struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Value     string `json:"value"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	Reason    string `json:"reason,omitempty"`
	// StillLive is true when the value is still present at the provider — i.e.
	// the retraction has not taken effect yet.
	StillLive bool `json:"stillLive"`
	// NotConfirmed is set when hz's last retraction was accepted by the
	// provider and a read-back found the value still live: "retraction not
	// confirmed". The tombstone stays pending and is retried each sync.
	NotConfirmed string `json:"notConfirmed,omitempty"`
}

type ZoneRecordsResponse struct {
	Zone       string             `json:"zone"`
	Records    []DNSRecordResp    `json:"records"`
	Tombstones []DNSTombstoneResp `json:"tombstones,omitempty"`
	// Declared is the zone's Zone.Records — what hz has been told to own —
	// whether or not it is live yet. Records above only shows what the
	// provider holds, so a declaration that has not published (a failed sync,
	// a drift block) was invisible there.
	Declared []DeclaredDNSRecordResp `json:"declared,omitempty"`
}

// DeclaredDNSRecordResp is one value hz has been told to publish.
type DeclaredDNSRecordResp struct {
	Name  string `json:"name"` // FQDN
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
	Note  string `json:"note,omitempty"`
	// Live is true when the provider holds exactly this value at this name.
	Live bool `json:"live"`
	// Instance names the hz instance that owns this record ("" = this hz's
	// own declaration). Read-only: it changes only by that instance's request
	// or by narrowing its grant.
	Instance string `json:"instance,omitempty"`
}

// DNSRecordSetRequest declares the complete value set hz owns at one
// (name, type), and publishes it: POST /api/v1/zones/records/set.
//
// Refused (409) when the provider holds a value at that (name, type) that hz
// did not publish and the request does not list — hz replaces whole record
// sets, so writing would delete someone else's record. List the value to adopt
// it. ExpectedFrom is the value set the caller saw live; a mismatch is refused
// (409, drift) rather than overwriting a change made since.
type DNSRecordSetRequest struct {
	Zone         string   `json:"zone,omitempty"` // derived from Name when empty
	Name         string   `json:"name"`
	Type         string   `json:"type"` // A, AAAA, CNAME, TXT, MX, NS (NS below the apex only: a delegation)
	Values       []string `json:"values"`
	TTL          int      `json:"ttl,omitempty"` // seconds; 0 keeps the declared TTL, else 300
	Note         string   `json:"note,omitempty"`
	ExpectedFrom []string `json:"expectedFrom"`
}

type DNSRecordSetResponse struct {
	OK      bool     `json:"ok"`
	Zone    string   `json:"zone"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Values  []string `json:"values"`
	Changed bool     `json:"changed"` // false when the provider already held exactly this set
}

// DNSDriftInfoResp describes an out-of-band change detected at a DNS provider
// that has halted sync.
type DNSDriftInfoResp struct {
	Zone       string   `json:"zone"`
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Expected   []string `json:"expected"`          // what hz last published
	Live       []string `json:"live"`              // what's live at the provider now
	Desired    []string `json:"desired,omitempty"` // what hz was about to write
	Reason     string   `json:"reason,omitempty"`  // "out-of-band-change" | "unclaimed-name"
	DetectedAt int64    `json:"detectedAt"`
}

type DNSDriftStatusResponse struct {
	Blocked bool              `json:"blocked"`
	Detail  *DNSDriftInfoResp `json:"detail,omitempty"`
}

// Host port map — reserved ports per host, derived from service backends,
// blue-green deploy next-backends, HAProxy, WireGuard, dnsmasq, and the admin
// server.

type HostPortEntry struct {
	Port    string `json:"port"`
	Proto   string `json:"proto"`
	Service string `json:"service"`
	Domain  string `json:"domain,omitempty"`
	// Forward marks a layer-4 port forward's reservation. hz ports next treats
	// these as taken for every protocol, not just their own.
	Forward bool `json:"forward,omitempty"`
	// Project is the owning service's project, DERIVED at response time and
	// never stored; "" is global (infra ports, and services with no project).
	Project string `json:"project"`
}

type HostPortMapResponse struct {
	Hosts      map[string][]HostPortEntry `json:"hosts"`
	Exclusions PortExclusionsResp         `json:"exclusions"`
}

// PortRange is an inclusive [from,to] port span (single port when to<=from).
type PortRange struct {
	From int    `json:"from"`
	To   int    `json:"to,omitempty"`
	Note string `json:"note,omitempty"`
	// Project attributes a custom exclusion; empty (omitted) is global, and
	// every built-in range is global. Allocation ignores it: an exclusion
	// denies the port to every project.
	Project string `json:"project,omitempty"`
}

// PortExclusionsResp carries the allocation denylist: Builtin is the read-only
// server default; Custom is the operator-editable set. Clients skip both.
type PortExclusionsResp struct {
	Builtin []PortRange `json:"builtin"`
	Custom  []PortRange `json:"custom"`
}

// PortExclusionsRequest replaces the custom exclusion list (whole-list).
type PortExclusionsRequest struct {
	Custom []PortRange `json:"custom"`
}

type DNSSyncAllResponse struct {
	OK      bool `json:"ok"`
	Updated int  `json:"updated"`
	Failed  int  `json:"failed"`
}

// Toggle admin

// ToggleAdminReq is POST /api/v1/vpn/peers/toggle-admin. Without Admin it
// flips the client's VPN-admin flag; with Admin it SETS it (idempotent).
type ToggleAdminReq struct {
	Name  string `json:"name"`
	Admin *bool  `json:"admin,omitempty"`
}

type ToggleAdminResponse struct {
	OK      bool `json:"ok"`
	IsAdmin bool `json:"isAdmin"`
}

// Trigger sync

type TriggerSyncResponse struct {
	OK      bool `json:"ok"`
	Started bool `json:"started"`
}

// Pending changes

// PendingChanges describes config edits made since the last successful full
// sync, computed by diffing the live config against the snapshot saved at that
// sync. Shared server-side, so a second admin's unsynced edits surface for
// everyone — the cue that a Sync is needed and what it will push.
type PendingChanges struct {
	HasPending bool          `json:"hasPending"`
	Count      int           `json:"count"` // number of changed services + zones
	Items      []PendingItem `json:"items"`
}

// PendingItem is one added, removed, or modified service or zone.
type PendingItem struct {
	Kind   string        `json:"kind"` // "service" | "zone"
	Name   string        `json:"name"`
	Change string        `json:"change"`           // "added" | "removed" | "modified"
	Fields []FieldChange `json:"fields,omitempty"` // changed fields (modified only)
}

// FieldChange is a single changed field within a modified item, before and
// after rendered as compact strings for display.
type FieldChange struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Run check

type RunCheckResponse struct {
	OK     bool   `json:"ok"`
	Status string `json:"status"`
}

// Check history

type CheckResult struct {
	Timestamp time.Time `json:"timestamp"`
	Status    string    `json:"status"`
	Latency   int64     `json:"latency"`
	Error     string    `json:"error,omitempty"`
}

type CheckHistoryResponse struct {
	Name    string        `json:"name"`
	Results []CheckResult `json:"results"`
}

// Bucketed check history — what the /checks page charts read.
//
// The raw form (every sample of every check) was quadratic to render: the
// chart's x-axis was the union of all checks' timestamps, so every check got
// a cell in every other check's columns. The server now buckets time into a
// fixed column count and run-length encodes each check's statuses, so a check
// that was up the whole window is one run regardless of fleet size.
//
// Field names are short because they repeat once per run per series.

// HistoryRunResp is a stretch of consecutive buckets holding one status.
// An empty status means no sample had landed yet.
type HistoryRunResp struct {
	Status string `json:"s"`
	From   int    `json:"f"`
	Len    int    `json:"n"`
}

// HistorySeriesResp is one check over the window.
type HistorySeriesResp struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Target  string `json:"target,omitempty"`
	Vantage string `json:"vantage,omitempty"`

	Runs []HistoryRunResp `json:"runs"`

	// Latency is one value per bucket, -1 where nothing was measured. The
	// slowest sample in the bucket, not the mean — a mean at this resolution
	// hides the spike worth seeing.
	Latency []int32 `json:"lat"`

	Samples int    `json:"samples"`
	Worst   string `json:"worst"`
	Steady  bool   `json:"steady"`
}

type BucketedHistoryResponse struct {
	From     int64               `json:"from"`     // unix ms at the start of bucket 0
	BucketMs int64               `json:"bucketMs"` // width of one bucket
	Buckets  int                 `json:"buckets"`
	Series   []HistorySeriesResp `json:"series"`
}

type ChecksOverview struct {
	Total   int `json:"total"`
	Healthy int `json:"healthy"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
}

// Domain SSL mutations

type DomainSSLAddRequest struct {
	Domain string `json:"domain"`
}

type DomainSSLAddResponse struct {
	OK      bool   `json:"ok"`
	Zone    string `json:"zone"`
	SubZone string `json:"subZone"`
}

type DomainSSLRemoveRequest struct {
	Domain string `json:"domain"`
	// Force drops the SubZone even when service domains would lose their only
	// SSL coverage. The UI never sets it; `hz domain ssl rm --confirm` does, so
	// an operator can deliberately return a service domain to plain HTTP.
	Force bool `json:"force,omitempty"`
}

// SSLTestIssueReq is POST /api/v1/ssl/test-issue: issue the zone's
// certificate against Let's Encrypt STAGING and keep none of it.
type SSLTestIssueReq struct {
	Zone string `json:"zone"`
}

// SSLTestIssueResp is the staging answer. OK false is a refusal from the CA or
// the DNS provider, with Error and the issuance Log saying where it stopped;
// nothing was written either way.
type SSLTestIssueResp struct {
	Zone     string   `json:"zone"`
	OK       bool     `json:"ok"`
	Error    string   `json:"error,omitempty"`
	SANs     []string `json:"sans"`
	Issuer   string   `json:"issuer,omitempty"`
	NotAfter string   `json:"notAfter,omitempty"` // RFC 3339
	Log      []string `json:"log"`
}

// Service integration

type ServiceIntegration struct {
	Name      string `json:"name"`
	Token     string `json:"token"`
	BaseURL   string `json:"baseURL"`
	HasDeploy bool   `json:"hasDeploy"`
	HasStatic bool   `json:"hasStatic"` // static-folder service: site upload available
	// Snippet is the ready-to-run hz-client script, HZ_URL and HZ_TOKEN filled
	// in. It is rendered by hz, once, so the UI, the CLI and the create
	// response cannot disagree about what to run.
	Snippet string `json:"snippet"`
}

// ServiceAddResp is the POST /api/v1/services/add answer: the new service's
// integration, so the token and the script to manage it arrive with the
// create. The token stays re-fetchable from GET /api/v1/services/integration.
type ServiceAddResp struct {
	OK                 bool `json:"ok"`
	ServiceIntegration `tstype:",extends"`
}

// HA Fleet

type HAFleetPeer struct {
	ID              string           `json:"id"`
	WGAddr          string           `json:"wgAddr"`
	Primary         bool             `json:"primary,omitempty"`
	Online          bool             `json:"online,omitempty"`
	LastSyncAt      string           `json:"lastSyncAt,omitempty"`
	LastSyncErr     string           `json:"lastSyncErr,omitempty"`
	IPTablesSummary *IPTablesSummary `json:"iptables_summary,omitempty"` // peer's local rule classification counts
}

// IPTablesSummary mirrors internal/iptables.Summary for the wire format.
// Kept here so the apitypes package is self-contained and tygo can emit it.
type IPTablesSummary struct {
	Expected int `json:"expected"`
	Stale    int `json:"stale"`
	Blessed  int `json:"blessed"`
	Unknown  int `json:"unknown"`
}

type HAStatusResponse struct {
	PeerID        string        `json:"peerId"`
	ConfigPrimary bool          `json:"configPrimary"`
	Peers         []HAFleetPeer `json:"peers"`
}

type HACreateJoinTokenRequest struct {
	PeerID   string `json:"peerId"`
	Topology string `json:"topology"` // "same-subnet" or "site-to-site"
	// Site-to-site fields
	RemoteEndpoint string `json:"remoteEndpoint,omitempty"` // e.g. "1.2.3.4:51830"
	VPNRange       string `json:"vpnRange,omitempty"`       // e.g. "10.0.2.0/24"
}

type HACreateJoinTokenResponse struct {
	OK       bool   `json:"ok"`
	Token    string `json:"token"`
	OneLiner string `json:"oneLiner"`
}

type HAJoinCompleteRequest struct {
	PeerID    string `json:"peer_id"`
	WGAddr    string `json:"wg_addr"`
	S2SPubKey string `json:"s2s_pubkey,omitempty"`
	VPNPubKey string `json:"vpn_pubkey"`
}

// System health — per-component facts for the SystemTab dashboard.
// This is the on-host view only. Downstream/network service health lives
// in /api/v1/checks (the Monitor package).

type ComponentHealth struct {
	Name         string         `json:"name"`          // "wireguard", "haproxy", "dnsmasq", "letsencrypt"
	Installed    bool           `json:"installed"`     // binary on PATH
	ConfigExists bool           `json:"config_exists"` // component config file present
	Enabled      bool           `json:"enabled"`       // systemd unit enabled at boot
	Running      bool           `json:"running"`       // systemd unit currently active
	Version      string         `json:"version,omitempty"`
	Extras       map[string]any `json:"extras,omitempty"` // component-specific facts
	Errors       []string       `json:"errors,omitempty"`
}

// CIDRAdviceResp warns that one of hz's ranges is a popular one, and is
// therefore likely to be the range a remote worker is already sitting on.
// Advice rather than a check with a fix: the remedy is renumbering a network,
// which no button can do.
type CIDRAdviceResp struct {
	Range   string `json:"range"`
	Risk    string `json:"risk"` // "high", "medium", "none"
	Reason  string `json:"reason,omitempty"`
	Suggest string `json:"suggest,omitempty"`
}

// PinnedIPResp is one service publishing a DNS record at an address this
// host does not hold. Legitimate when the name really does point elsewhere;
// silently wrong when it is a former address of this connection, which keeps
// publishing after every renumber.
type PinnedIPResp struct {
	Service   string   `json:"service"`
	Domains   []string `json:"domains"`
	Pinned    []string `json:"pinned"`
	HostIP    string   `json:"hostIp"`
	Redundant bool     `json:"redundant"`
}

type SystemHealthResponse struct {
	Components []ComponentHealth `json:"components"`
	// Dependencies is every command this config requires, present or not
	// (autoheal.Check): the list startup warns from and `homelab-horizon
	// check` prints. Installing is CLI-only by design — InstallHint is the
	// command, there is no HTTP install.
	Dependencies         []DependencyStatus `json:"dependencies"`
	InstallHint          string             `json:"install_hint"`
	LANAdvice            *CIDRAdviceResp    `json:"lan_advice,omitempty"`
	VPNAdvice            *CIDRAdviceResp    `json:"vpn_advice,omitempty"`
	PinnedIPs            []PinnedIPResp     `json:"pinned_ips,omitempty"`
	PublicIP             string             `json:"publicIP,omitempty"`
	IPForwarding         bool               `json:"ip_forwarding"`
	IPForwardingError    string             `json:"ip_forwarding_error,omitempty"`
	HorizonUnitInstalled bool               `json:"horizon_unit_installed"`
	HorizonEnabled       bool               `json:"horizon_enabled"`
	HorizonRunning       bool               `json:"horizon_running"`
}

// DoctorFinding is one result of `hz doctor` (GET /api/v1/doctor), which the
// System tab's Doctor card renders too, so the page and the CLI read one list.
//
// Status is "ok", "failing", "warning" (a risk the operator may accept; failing
// under --pci), "unknown" (hz could not measure — not a shade of failing; a
// --deep check not run is unknown) or "info" (true and worth knowing, nothing
// to fix). Fix is the exact command or step; Evidence says
// what was measured and how, so a reader can check the claim.
type DoctorFinding struct {
	Check    string `json:"check"`
	Subject  string `json:"subject"`
	Status   string `json:"status"`
	Problem  string `json:"problem"`
	Fix      string `json:"fix,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// DoctorResp is every finding, in check order. Deep says whether the checks
// that ask outside hz (DNS providers, public DNS) ran; PCI whether warnings
// that PCI DSS forbids were judged failing.
type DoctorResp struct {
	Deep     bool            `json:"deep"`
	PCI      bool            `json:"pci"`
	Findings []DoctorFinding `json:"findings"`
}

// DependencyStatus is one command hz needs for this config, and whether it is
// on PATH. Purpose says what stops working without it.
type DependencyStatus struct {
	Name    string `json:"name"`
	Binary  string `json:"binary"`
	Package string `json:"package"`
	Purpose string `json:"purpose"`
	Present bool   `json:"present"`
	// Optional: folded in when present, never run by hz (the node exporter).
	// Not counted as missing.
	Optional bool `json:"optional,omitempty"`
}

// Live host metrics — point-in-time snapshot. CPU/network counters are
// monotonic raw values; the client subtracts adjacent samples to derive
// rates, which keeps the backend stateless and avoids cross-client
// interference when multiple browsers poll at different intervals.

type CPUMetric struct {
	User    uint64 `json:"user"`
	Nice    uint64 `json:"nice"`
	System  uint64 `json:"system"`
	Idle    uint64 `json:"idle"`
	IOWait  uint64 `json:"iowait"`
	IRQ     uint64 `json:"irq"`
	SoftIRQ uint64 `json:"softirq"`
	Steal   uint64 `json:"steal"`
	Cores   int    `json:"cores"`
}

type MemoryMetric struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	SwapTotalBytes uint64 `json:"swap_total_bytes"`
	SwapUsedBytes  uint64 `json:"swap_used_bytes"`
}

type NetworkIface struct {
	Iface   string `json:"iface"`
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
}

type DiskMetric struct {
	Mount      string `json:"mount"`
	FSType     string `json:"fs_type"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

type SystemMetricsResponse struct {
	TS            int64          `json:"ts"`
	CPU           CPUMetric      `json:"cpu"`
	Memory        MemoryMetric   `json:"memory"`
	Network       []NetworkIface `json:"network"`
	Disks         []DiskMetric   `json:"disks"`
	Load1         float64        `json:"load1"`
	Load5         float64        `json:"load5"`
	Load15        float64        `json:"load15"`
	UptimeSeconds float64        `json:"uptime_seconds"`
}

// --- Service deletion preview ---

// Orphan kinds: which subsystem the leftover state lives in.
const (
	OrphanKindHTTPS       = "https"
	OrphanKindExternalDNS = "external-dns"
	OrphanKindInternalDNS = "internal-dns"
)

// Orphan actions: what deleting the service does to this piece of state.
//
//	OrphanActionDelete — outlives the service and hz can retract it, but only
//	                     if asked. These are what force --delete-orphans /
//	                     --keep-orphans.
//	OrphanActionAuto   — derived state, rewritten wholesale on the next sync.
//	                     Reported so the operator sees the full picture.
//	OrphanActionKeep   — shared with something else (a wildcard SubZone, another
//	                     service) and so never removed by a single delete.
const (
	OrphanActionDelete = "delete"
	OrphanActionAuto   = "auto"
	OrphanActionKeep   = "keep"
)

// ServiceDeleteOrphan is one piece of state that outlives a service deletion.
type ServiceDeleteOrphan struct {
	Kind   string `json:"kind"`
	Action string `json:"action"`
	Domain string `json:"domain"`
	Detail string `json:"detail"` // human-readable, already explains the consequence

	// HTTPS
	Zone    string `json:"zone,omitempty"`
	SubZone string `json:"subZone,omitempty"`

	// External DNS
	RecordType string   `json:"recordType,omitempty"`
	Values     []string `json:"values,omitempty"`
	TTL        int      `json:"ttl,omitempty"`
}

type ServiceDeletePreviewRequest struct {
	Name string `json:"name"`
}

type ServiceDeletePreviewResponse struct {
	Service string                `json:"service"`
	Domains []string              `json:"domains"`
	Orphans []ServiceDeleteOrphan `json:"orphans"`
}

// TombstoneCancelRequest withdraws a pending deletion. Deletion intent is
// deliberately durable, so abandoning it has to be an explicit act rather than
// something that decays on its own.
type TombstoneCancelRequest struct {
	Zone  string `json:"zone"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// NtfySettingsResp is hz's ntfy notification target as the settings page sees
// it. The access token is never included — only whether one is stored.
type NtfySettingsResp struct {
	URL          string `json:"url"`
	HasNtfyToken bool   `json:"hasNtfyToken"`
}

// NtfySettingsReq is what the settings page sends back. An empty URL turns
// notifications off. An empty Token keeps the stored one (the page never has
// it to send back); ClearToken removes it.
type NtfySettingsReq struct {
	URL        string `json:"url"`
	Token      string `json:"token,omitempty"`
	ClearToken bool   `json:"clearToken,omitempty"`
}

// OIDCSettingsResp is the single-sign-on configuration as the settings page
// sees it. The client secret is never included — only whether one is stored.
type OIDCSettingsResp struct {
	Enabled             bool                `json:"enabled"`
	Issuer              string              `json:"issuer,omitempty"`
	ClientID            string              `json:"clientId,omitempty"`
	SecretStored        bool                `json:"secretStored"`
	Name                string              `json:"name,omitempty"`
	Scopes              []string            `json:"scopes,omitempty"`
	GroupsClaim         string              `json:"groupsClaim,omitempty"`
	AllowedGroups       []string            `json:"allowedGroups,omitempty"`
	AdminGroups         []string            `json:"adminGroups,omitempty"`
	AllowedEmailDomains []string            `json:"allowedEmailDomains,omitempty"`
	RequiredClaims      map[string][]string `json:"requiredClaims,omitempty"`
	AutoProvision       bool                `json:"autoProvision"`

	// RedirectURI is derived from admin_url and must be registered with the
	// provider verbatim. Read-only: hz owns it.
	RedirectURI string `json:"redirectUri"`
	// NotReady explains why SSO cannot be offered even though it is enabled.
	NotReady string `json:"notReady,omitempty"`
}

// OIDCSettingsReq is what the settings page sends back.
type OIDCSettingsReq struct {
	Enabled             bool                `json:"enabled"`
	Issuer              string              `json:"issuer"`
	ClientID            string              `json:"clientId"`
	ClientSecret        string              `json:"clientSecret,omitempty"` // empty means "keep the stored one"
	ClearSecret         bool                `json:"clearSecret,omitempty"`
	Name                string              `json:"name,omitempty"`
	Scopes              []string            `json:"scopes,omitempty"`
	GroupsClaim         string              `json:"groupsClaim,omitempty"`
	AllowedGroups       []string            `json:"allowedGroups,omitempty"`
	AdminGroups         []string            `json:"adminGroups,omitempty"`
	AllowedEmailDomains []string            `json:"allowedEmailDomains,omitempty"`
	RequiredClaims      map[string][]string `json:"requiredClaims,omitempty"`
	AutoProvision       bool                `json:"autoProvision"`
}

// OIDCDiscoverResp reports what a provider's discovery document says, so a
// misconfigured issuer fails here with a reason instead of at sign-in time
// with none.
type OIDCDiscoverResp struct {
	OK                   bool   `json:"ok"`
	Error                string `json:"error,omitempty"`
	Issuer               string `json:"issuer,omitempty"`
	AuthorizationEndoint string `json:"authorizationEndpoint,omitempty"`
	TokenEndpoint        string `json:"tokenEndpoint,omitempty"`
	UserInfoEndpoint     string `json:"userinfoEndpoint,omitempty"`
	JWKSURI              string `json:"jwksUri,omitempty"`
}

// --- Config manager -------------------------------------------------------
//
// Admin-facing DTOs only. The machine protocol — what an agent on a box posts
// and receives — lives in the top-level configmgr package, because a client has
// to import it and internal/ forbids that. The split is deliberate: hz can
// reshape these without breaking a fleet.
//
// NOTHING here carries a config value. Every value is sealed and hz holds no
// key, so the admin UI shows key names, bindings, ranges, sequences, lineage
// and state — never content. A UI that wants to show a value has to be given a
// key, and the decision on 2026-09-18 was that it never is: the ceremony lives
// in the hz CLI, because a browser served by hz cannot defend against hz.

// CMRegistrationResp is one row of the approval queue.
//
// WrappedEnvKey is deliberately absent. It is ciphertext and unopenable, but an
// approval queue has no business carrying key material, and a projection that
// never selects it cannot leak it into a log, a screenshot or a bug report.
type CMRegistrationResp struct {
	ID          string `json:"id"`
	MachineID   string `json:"machineId"`
	MachineName string `json:"machineName"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	App         string `json:"app"`
	Role        string `json:"role"`
	Version     string `json:"version"`
	State       string `json:"state"`

	// ObservedVersion is what this instance last reported it is RUNNING, and
	// Version is what it was running when an admin reviewed the tuple. They are
	// the same on the first boot and diverge on every upgrade afterwards, which
	// is the point: the desired/observed drift is the rollout.
	//
	// It is reported per INSTANCE, never per machine — redline's `current` and
	// `next` slots share a box and run different versions mid-deploy — so it
	// lives on this shape and not on CMMachineResp.
	ObservedVersion string `json:"observedVersion,omitempty"`
	// ObservedBuild is the `git describe` string beside it. Provenance only:
	// nothing sorts or compares it, and it may not be semver at all.
	ObservedBuild string `json:"observedBuild,omitempty"`
	// ObservedAt is when that report arrived. Without it a version string
	// cannot be told from one a box stopped reporting a month ago, so an
	// omitted ObservedAt must read as "never reported", never as "now".
	ObservedAt string `json:"observedAt,omitempty"`

	// Fingerprint of the machine's public key, for the approver to compare
	// against what the box printed. This is the ONLY defence against hz
	// substituting its own key at approval, so the UI must make comparing it a
	// blocking step rather than a displayed convenience — and should require
	// typing it rather than eyeballing, because a human reliably compares the
	// first group and the last.
	Fingerprint string `json:"fingerprint"`

	// EnrolledEnvironment is what the box claimed when it first enrolled. It is
	// not authoritative and nothing resolves against it; it is here so a
	// mismatch with Environment surfaces in the queue, which is one of the few
	// signals against a machine-name squat.
	EnrolledEnvironment string `json:"enrolledEnvironment,omitempty"`

	// WrapKeyID is which environment key this registration was granted, so the
	// UI can show which boxes still hold an old one after a rotation. Without
	// this there is nothing to compare a current-key pointer against.
	WrapKeyID string `json:"wrapKeyId,omitempty"`

	ApprovedBy   string `json:"approvedBy,omitempty"`
	ApprovedAt   string `json:"approvedAt,omitempty"`
	DeniedReason string `json:"deniedReason,omitempty"`
	CreatedAt    string `json:"createdAt"`
	LastSeenAt   string `json:"lastSeenAt,omitempty"`
}

// CMMachineResp is one enrolled box, and — because the same shape answers the
// read a removal is previewed from — everything removing it would destroy.
//
// Registrations and SecretKeys are here for exactly that reason. `hz config remove`
// has to be able to show an operator what is about to go, and a count alone
// ("3 registrations") does not let them recognise the box they meant. They
// carry no key material: CMRegistrationResp has no field for a wrapped key, and
// SecretKeys is names only, which is the same rule ListMachineSecretKeys
// enforces one layer down.
type CMMachineResp struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	// EnrolledEnvironment is what the box claimed when it enrolled. Not
	// authoritative — see CMRegistrationResp — and shown so an operator can
	// tell two same-named enrolments apart.
	EnrolledEnvironment string `json:"enrolledEnvironment"`

	// Fingerprint of the machine's public key. For a removal it is the one
	// field that distinguishes "the box I rebuilt" from "a box that took this
	// name": the operator can compare it against what the old box printed.
	Fingerprint string `json:"fingerprint"`

	CreatedAt  string `json:"createdAt"`
	LastSeenAt string `json:"lastSeenAt,omitempty"`

	Registrations []CMRegistrationResp `json:"registrations,omitempty"`

	// SecretKeys names the machine-scoped secrets sealed to this box's public
	// key — names, never values, and there is no field here that could carry
	// one.
	SecretKeys []string `json:"secretKeys,omitempty"`
}

// CMMachineRemovedResp reports what a removal actually destroyed.
//
// It is a count of rows and not a success flag, because the counts are the
// thing an operator has to be able to check against the preview they approved.
// A removal that reports more grants than the preview showed means the box
// registered somewhere new between the two calls, and that is worth seeing.
//
// REMOVAL IS NOT REVOCATION, and nothing built on this may say it is. A box
// that was ever approved unwrapped its environment key onto its own disk;
// deleting hz's copy of the wrapped blob reaches none of it. See
// db.DeleteMachine.
type CMMachineRemovedResp struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	RegistrationsRemoved int `json:"registrationsRemoved"`
	// GrantsRemoved counts the subset that were approved — the ones that held
	// a wrapped environment key. Separate from the total because a pending row
	// disappearing costs nothing and an approved one is a box that stops being
	// served config.
	GrantsRemoved  int `json:"grantsRemoved"`
	SecretsRemoved int `json:"secretsRemoved"`
}

// CMApproveReq carries the wrapped environment key minted on a client.
//
// hz relays this and cannot open it. hz MUST still parse the envelope header
// and refuse a blob whose recipient fingerprint does not match the
// registration's stored public key — it can do that for free, and without it
// approval degrades from a cryptographic grant to an unvalidated flag, and a
// blob wrapped to the wrong key stores cleanly and bricks the box at boot.
type CMApproveReq struct {
	WrappedEnvKey string `json:"wrappedEnvKey"` // base64 KindWrappedEnvKey envelope
	WrapKeyID     string `json:"wrapKeyId"`
}

// CMDenyReq refuses a registration. The reason is required: a denial with no
// stated cause is indistinguishable from a mistake six months later.
//
// Denying clears hz's copy of the wrapped key. That is NOT a revocation — a box
// that was ever approved already holds the key unwrapped on its own disk — and
// the UI must not describe it as one.
type CMDenyReq struct {
	Reason string `json:"reason"`
}

// CMConfigValueReq is one key of a config being blessed. Sealed only; there is
// no plaintext field because there is no plaintext path.
type CMConfigValueReq struct {
	Key     string `json:"key"`
	Binding string `json:"binding"` // invariant | env
	Sealed  string `json:"sealed"`  // base64 envelope, sealed on the client
	KeyID   string `json:"keyId"`

	// Origin is normally inferred — a value naming a source config was
	// promoted, one naming none was set here — and is sent explicitly for
	// exactly one case: "awaiting", a key a promotion DECLARED in this
	// environment and carried no value for. It cannot be inferred, because an
	// awaiting value looks like an omission and must not be read as one: it
	// carries no Sealed and no KeyID, which for any other origin is the
	// refusal ErrValueOmitted.
	Origin string `json:"origin,omitempty"` // direct | promoted | awaiting

	// SourceConfigID is set when this value was promoted rather than authored
	// here, and it is what makes drift readable off the graph instead of
	// inferred by comparison. hz cannot verify the claim — it cannot read
	// either value — so lineage records what the promoting client asserted.
	// An awaiting value names the promotion that declared it, which is the
	// answer to "who left this blank".
	SourceConfigID string `json:"sourceConfigId,omitempty"`
}

// CMCreateConfigReq blesses a config. Ranges are immutable afterwards, so this
// is the only moment the operator is present to be told no.
type CMCreateConfigReq struct {
	Project     string             `json:"project"`
	Environment string             `json:"environment"`
	App         string             `json:"app"`
	Role        string             `json:"role"`
	MinVer      string             `json:"minVer"`
	MaxVer      string             `json:"maxVer,omitempty"` // empty means open-ended
	Values      []CMConfigValueReq `json:"values"`
}

// CMConfigValueResp describes a value without disclosing it. Sealed is included
// so a CLI holding the key can decrypt locally; a UI simply ignores it.
type CMConfigValueResp struct {
	Key            string `json:"key"`
	Binding        string `json:"binding"`
	KeyID          string `json:"keyId"`
	Origin         string `json:"origin"` // direct | promoted | awaiting
	SourceConfigID string `json:"sourceConfigId,omitempty"`
	Sealed         string `json:"sealed,omitempty"` // absent once tombstoned, and while awaiting
	TombstonedAt   string `json:"tombstonedAt,omitempty"`
	TombstonedBy   string `json:"tombstonedBy,omitempty"`
}

// CMConfigResp is one blessed config.
type CMConfigResp struct {
	ID          string              `json:"id"`
	Project     string              `json:"project"`
	Environment string              `json:"environment"`
	App         string              `json:"app"`
	Role        string              `json:"role"`
	MinVer      string              `json:"minVer"`
	MaxVer      string              `json:"maxVer,omitempty"`
	Sequence    int64               `json:"sequence"`
	CreatedAt   string              `json:"createdAt"`
	CreatedBy   string              `json:"createdBy"`
	Values      []CMConfigValueResp `json:"values,omitempty"`
}

// CMResolveResp answers "what would a box at this version get" — and, equally,
// what it would NOT get.
//
// Shadowed is not decoration. Several open-ended configs at one address is the
// normal shape of supersession, so resolution always has candidates it passed
// over; silent resolution is fine only when you can ask what it resolved to.
type CMResolveResp struct {
	Winner   *CMConfigResp  `json:"winner,omitempty"`
	Shadowed []CMConfigResp `json:"shadowed,omitempty"`
	Error    string         `json:"error,omitempty"` // set when nothing matches
}

// CMPromotionGateResp is the diff-and-gate, run before a promotion is offered.
//
// Blocked names the environment-bound keys the target has no value for. That is
// the whole reason promotion is a gate rather than a copy, and hz can compute it
// without reading a single value: it asks whether a key is bound, never what it
// holds.
// Edge is the SECOND gate and it is separate from OK on purpose. OK is about
// VALUES — does the target already hold every environment-bound key. Edge is
// about the LADDER — is this promotion one the declared environments allow at
// all. A promotion can be fine on one and refused on the other, and collapsing
// them into a single boolean would make the refusal unreadable.
type CMPromotionGateResp struct {
	SourceConfigID string   `json:"sourceConfigId"`
	TargetEnv      string   `json:"targetEnv"`
	Promotes       []string `json:"promotes"`          // invariant keys that would carry
	Blocked        []string `json:"blocked,omitempty"` // env-bound keys unbound in the target
	OK             bool     `json:"ok"`

	// Edge is hz's answer about the declared promotion edge. A client must
	// require it: a gate response that simply omits the edge is a refusal that
	// never arrived, and this is an irreversible operation on production
	// credentials. Nil means hz did not answer, which is not the same as
	// "allowed".
	Edge *CMPromotionEdgeResp `json:"edge,omitempty"`
}

// CMPromotionEdgeResp describes the declared edge a promotion would travel.
//
// Error is set when the promotion is refused and is a sentence, not a code. Upward
// says whether it climbs the ladder by PostureRank; Forcible says whether an
// operator may override the refusal, and only a not-upward refusal ever is — a
// missing edge is a declaration that does not exist, and no flag can invent it.
type CMPromotionEdgeResp struct {
	// Project is the project whose rungs these are. It is the project the
	// CALLER NAMED, not one hz worked out: `hz config promote --project` sends
	// it, and the promotion gate reads config.Environments to check the edge.
	// It used to be "the project we resolved for you" — a narrowing hint that
	// was required only when a bare environment name was ambiguous — which was
	// the config address's missing project coordinate showing through on one
	// surface. The address names the project now; this field only echoes it.
	Project       string `json:"project,omitempty"`
	SourceEnv     string `json:"sourceEnv"`
	SourcePosture string `json:"sourcePosture,omitempty"`
	TargetEnv     string `json:"targetEnv"`
	TargetPosture string `json:"targetPosture,omitempty"`
	// DeclaredFrom is the target's `from`. Empty means the target declares none,
	// which is the missing-edge case and is reported by name in Error.
	DeclaredFrom string `json:"declaredFrom,omitempty"`
	Upward       bool   `json:"upward"`
	OK           bool   `json:"ok"`
	Forcible     bool   `json:"forcible,omitempty"`
	Error        string `json:"error,omitempty"`
}

// CMCurrentKeyReq / CMCurrentKeyResp carry the advisory current-key pointer.
//
// hz stores an id, never a key. The pointer exists so every client learns a
// rotation happened instead of each laptop drifting alone — and so the boxes
// still holding an old key are a query rather than a guess. Clients must treat
// it as a cross-check: refuse to SEAL on disagreement, only warn on OPEN. A
// client that obeyed it would let a compromised hz pin everyone to a key it had
// already stolen.
type CMCurrentKeyReq struct {
	KeyID string `json:"keyId"`
}

type CMCurrentKeyResp struct {
	Project     string `json:"project"`
	Environment string `json:"environment"`
	App         string `json:"app"`
	Role        string `json:"role"`
	KeyID       string `json:"keyId,omitempty"` // absent means no pointer is set
	SetBy       string `json:"setBy,omitempty"`
	SetAt       string `json:"setAt,omitempty"`
}
