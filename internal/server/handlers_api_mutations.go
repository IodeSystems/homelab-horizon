package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/dns"
	"github.com/iodesystems/homelab-horizon/internal/letsencrypt"
)

func writeJSONOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}

// requestProxyTimeouts converts API timeout overrides into config form,
// clamping negatives to zero. Returns nil when no timeout is set so the
// HAProxy defaults section stays in effect.
func requestProxyTimeouts(t *apitypes.ServiceRequestTimeouts) *config.ProxyTimeouts {
	if t == nil {
		return nil
	}
	clamp := func(n int) int {
		if n < 0 {
			return 0
		}
		return n
	}
	pt := &config.ProxyTimeouts{
		ConnectSeconds: clamp(t.ConnectSeconds),
		ServerSeconds:  clamp(t.ServerSeconds),
		TunnelSeconds:  clamp(t.TunnelSeconds),
	}
	if pt.ConnectSeconds == 0 && pt.ServerSeconds == 0 && pt.TunnelSeconds == 0 {
		return nil
	}
	return pt
}

// requestIntegrations converts the write-path integrations DTO into config form.
// Returns nil when metrics is absent or disabled (Enabled=false), so a service
// with no target contributes nothing to the scrape config.
func requestIntegrations(in *apitypes.ServiceRequestIntegrations) *config.Integrations {
	if in == nil || in.Metrics == nil || !in.Metrics.Enabled {
		return nil
	}
	return &config.Integrations{
		Metrics: &config.MetricsIntegration{
			Path:   in.Metrics.Path,
			Bearer: in.Metrics.Bearer,
		},
	}
}

// requestForwards converts API forwards to config form. Validation is
// config.ValidateForwards, run by AddService and by the edit handler.
func requestForwards(in []apitypes.ServiceForward) []config.Forward {
	if len(in) == 0 {
		return nil
	}
	out := make([]config.Forward, len(in))
	for i, f := range in {
		out[i] = config.Forward{
			Proto:       strings.ToLower(strings.TrimSpace(f.Proto)),
			Port:        f.Port,
			Backend:     strings.TrimSpace(f.Backend),
			Name:        f.Name,
			Description: f.Description,
		}
	}
	return out
}

// forwardsResp converts config forwards to the API shape.
func forwardsResp(in []config.Forward) []apitypes.ServiceForward {
	if len(in) == 0 {
		return nil
	}
	out := make([]apitypes.ServiceForward, len(in))
	for i, f := range in {
		out[i] = apitypes.ServiceForward{
			Proto: f.Proto, Port: f.Port, Backend: f.Backend,
			Name: f.Name, Description: f.Description,
		}
	}
	return out
}

// requestPlacement reads the two optional placement fields off a service
// request, falling back to what the record already says.
//
// nil means "leave it alone" — see ServiceRequest.Project for why these are
// pointers — so the fallback is what makes an edit from a client that does not
// know about the tree (the web UI, today) leave the assignment untouched rather
// than clearing it.
func requestPlacement(req *apitypes.ServiceRequest, current config.Service) (project, environment string) {
	project, environment = current.Project, current.Environment
	if req.Project != nil {
		project = strings.TrimSpace(*req.Project)
	}
	if req.Environment != nil {
		environment = strings.TrimSpace(*req.Environment)
	}
	return project, environment
}

func serviceRequestToService(req *apitypes.ServiceRequest) config.Service {
	project, environment := requestPlacement(req, config.Service{})
	svc := config.Service{
		Name:          req.Name,
		Domains:       req.Domains,
		Integrations:  requestIntegrations(req.Integrations),
		Dormant:       req.Dormant,
		DormantReason: req.DormantReason,
		Forwards:      requestForwards(req.Forwards),
		Project:       project,
		Environment:   environment,
	}
	if req.InternalDNS != nil && req.InternalDNS.IP != "" {
		svc.InternalDNS = &config.InternalDNS{IP: req.InternalDNS.IP}
	}
	if req.ExternalDNS != nil {
		ttl := req.ExternalDNS.TTL
		if ttl <= 0 {
			ttl = 300
		}
		extDNS := &config.ExternalDNS{TTL: ttl}
		if len(req.ExternalDNS.IPs) > 0 {
			extDNS.IPs = req.ExternalDNS.IPs
		} else if req.ExternalDNS.IP != "" {
			extDNS.IPs = []string{req.ExternalDNS.IP}
		}
		svc.ExternalDNS = extDNS
	}
	if req.Proxy != nil && (req.Proxy.Backend != "" || req.Proxy.StaticRoot != "" || req.Proxy.Self || req.Proxy.Static) {
		svc.Proxy = &config.ProxyConfig{
			Backend:      req.Proxy.Backend,
			StaticRoot:   req.Proxy.StaticRoot,
			Self:         req.Proxy.Self,
			SPA:          req.Proxy.SPA,
			InternalOnly: req.Proxy.InternalOnly,
			BackendProto: req.Proxy.BackendProto,
			PublicPaths:  req.Proxy.PublicPaths,
		}
		if req.Proxy.HealthCheck != nil && req.Proxy.HealthCheck.Path != "" {
			svc.Proxy.HealthCheck = &config.HealthCheck{Path: req.Proxy.HealthCheck.Path}
		}
		if req.Proxy.Deploy != nil && req.Proxy.Deploy.NextBackend != "" {
			svc.Proxy.Deploy = &config.DeployConfig{
				NextBackend: req.Proxy.Deploy.NextBackend,
				Token:       config.GenerateDeployToken(),
				ActiveSlot:  "a",
				Balance:     req.Proxy.Deploy.Balance,
			}
		}
		svc.Proxy.Timeouts = requestProxyTimeouts(req.Proxy.Timeouts)
	}
	return svc
}

// applyManagedStaticRoot fills an hz-managed default static_root
// (config.StaticWebDir/<name>) when the request asked for static serving
// (proxy.static) but supplied no explicit path. No-op when a path was given or
// another backend source (backend/self) is set. Must run inside an updateConfig
// closure so uniqueness is checked against the live service list.
func applyManagedStaticRoot(cfg *config.Config, p *config.ProxyConfig, name string, reqProxy *apitypes.ServiceRequestProxy) {
	if p == nil || reqProxy == nil {
		return
	}
	if reqProxy.Static && p.StaticRoot == "" && p.Backend == "" && !p.Self {
		p.StaticRoot = cfg.DeriveStaticRoot(name)
	}
}

// POST /api/v1/services/add
func (s *Server) handleAPIAddService(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.ServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	if req.Name == "" || len(req.Domains) == 0 {
		writeJSONError(w, http.StatusBadRequest, "Name and domains required")
		return
	}

	// Clean domains
	var domains []string
	for _, d := range req.Domains {
		d = strings.TrimSpace(d)
		if d != "" {
			domains = append(domains, d)
		}
	}
	req.Domains = domains

	svc := serviceRequestToService(&req)
	// Minted here, not at the next restart: the create answer carries it.
	svc.EnsureToken()

	// Placement is checked BEFORE updateConfig, which stores the new config and
	// only then saves it: a service naming an undeclared project would be live
	// by the time Save refused it, and the operator would meet the refusal as a
	// raw validator string rather than the command that declares the project.
	if err := s.cfg().CheckAssignment(svc.Name, svc.Project, svc.Environment); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	var addErr error
	if err := s.updateConfig(func(cfg *config.Config) {
		applyManagedStaticRoot(cfg, svc.Proxy, svc.Name, req.Proxy)
		addErr = cfg.AddService(svc)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if addErr != nil {
		writeJSONError(w, http.StatusBadRequest, addErr.Error())
		return
	}

	s.syncServices()
	added := svc
	for i := range s.cfg().Services {
		if s.cfg().Services[i].Name == svc.Name {
			added = s.cfg().Services[i]
			break
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.ServiceAddResp{OK: true, ServiceIntegration: serviceIntegration(&added, s.integrationBaseURL(r))})
}

// PUT /api/v1/services/edit
func (s *Server) handleAPIEditService(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST or PUT required")
		return
	}

	var req apitypes.ServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	if req.OriginalName == "" || req.Name == "" || len(req.Domains) == 0 {
		writeJSONError(w, http.StatusBadRequest, "originalName, name, and domains required")
		return
	}

	// Clean domains
	var domains []string
	for _, d := range req.Domains {
		d = strings.TrimSpace(d)
		if d != "" {
			domains = append(domains, d)
		}
	}
	// Before updateConfig, which stores before Save validates.
	for _, d := range domains {
		if err := s.cfg().ServiceDomainDelegationError(req.Name, d); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	forwards := requestForwards(req.Forwards)

	// Placement, resolved against the record as it stands and checked before
	// anything is stored — updateConfig publishes first and saves second, so an
	// undeclared project would go live before Save refused it. A request that
	// names neither field (every web-UI edit) resolves to what is already there,
	// which is what keeps an edit from quietly unassigning a service.
	var project, environment string
	for _, svc := range s.cfg().Services {
		if svc.Name == req.OriginalName {
			project, environment = requestPlacement(&req, svc)
			if err := s.cfg().CheckAssignment(req.Name, project, environment); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			break
		}
	}

	var found bool
	var editErr error
	if err := s.updateConfig(func(cfg *config.Config) {
		for i := range cfg.Services {
			if cfg.Services[i].Name != req.OriginalName {
				continue
			}
			found = true
			// Checked before anything is assigned, so a rejected forward
			// leaves the service exactly as it was.
			if err := cfg.ValidateForwards(forwards, req.OriginalName); err != nil {
				editErr = err
				return
			}
			// What a refused proxy (below) restores: fields are assigned one
			// by one, so refusing late must put every one of them back.
			orig := cfg.Services[i]
			cfg.Services[i].Name = req.Name
			cfg.Services[i].Domains = domains
			cfg.Services[i].Forwards = forwards
			cfg.Services[i].Project = project
			cfg.Services[i].Environment = environment

			// Internal DNS
			if req.InternalDNS != nil && req.InternalDNS.IP != "" {
				cfg.Services[i].InternalDNS = &config.InternalDNS{IP: req.InternalDNS.IP}
			} else {
				cfg.Services[i].InternalDNS = nil
			}

			cfg.Services[i].Dormant = req.Dormant
			cfg.Services[i].DormantReason = req.DormantReason

			// External DNS
			if req.ExternalDNS != nil {
				ttl := req.ExternalDNS.TTL
				if ttl <= 0 {
					ttl = 300
				}
				extDNS := &config.ExternalDNS{TTL: ttl}
				if len(req.ExternalDNS.IPs) > 0 {
					extDNS.IPs = req.ExternalDNS.IPs
				} else if req.ExternalDNS.IP != "" {
					extDNS.IPs = []string{req.ExternalDNS.IP}
				}
				cfg.Services[i].ExternalDNS = extDNS
			} else {
				cfg.Services[i].ExternalDNS = nil
			}

			// Proxy
			if req.Proxy != nil && (req.Proxy.Backend != "" || req.Proxy.StaticRoot != "" || req.Proxy.Self || req.Proxy.Static) {
				// Preserve existing deploy config (token/activeSlot) and the
				// maintenance page, which the editor doesn't round-trip.
				var existingDeploy *config.DeployConfig
				var existingMaintenancePage string
				if cfg.Services[i].Proxy != nil {
					existingDeploy = cfg.Services[i].Proxy.Deploy
					existingMaintenancePage = cfg.Services[i].Proxy.MaintenancePage
				}
				cfg.Services[i].Proxy = &config.ProxyConfig{
					Backend:         req.Proxy.Backend,
					StaticRoot:      req.Proxy.StaticRoot,
					Self:            req.Proxy.Self,
					SPA:             req.Proxy.SPA,
					InternalOnly:    req.Proxy.InternalOnly,
					MaintenancePage: existingMaintenancePage,
					Timeouts:        requestProxyTimeouts(req.Proxy.Timeouts),
					BackendProto:    req.Proxy.BackendProto,
					PublicPaths:     req.Proxy.PublicPaths,
				}
				applyManagedStaticRoot(cfg, cfg.Services[i].Proxy, req.Name, req.Proxy)
				if req.Proxy.HealthCheck != nil && req.Proxy.HealthCheck.Path != "" {
					cfg.Services[i].Proxy.HealthCheck = &config.HealthCheck{Path: req.Proxy.HealthCheck.Path}
				}
				// Handle deploy config from request
				if req.Proxy.Deploy != nil && req.Proxy.Deploy.NextBackend != "" {
					if existingDeploy != nil {
						existingDeploy.NextBackend = req.Proxy.Deploy.NextBackend
						existingDeploy.Balance = req.Proxy.Deploy.Balance
						cfg.Services[i].Proxy.Deploy = existingDeploy
					} else {
						cfg.Services[i].Proxy.Deploy = &config.DeployConfig{
							NextBackend: req.Proxy.Deploy.NextBackend,
							Token:       config.GenerateDeployToken(),
							ActiveSlot:  "a",
							Balance:     req.Proxy.Deploy.Balance,
						}
					}
				} else if existingDeploy != nil && (req.Proxy.Deploy == nil || req.Proxy.Deploy.NextBackend == "") {
					cfg.Services[i].Proxy.Deploy = nil
				}
			} else {
				cfg.Services[i].Proxy = nil
			}

			// Integrations: full-replace, mirroring Proxy/DNS. The write path
			// round-trips this, so an omit means "off".
			cfg.Services[i].Integrations = requestIntegrations(req.Integrations)

			// The add path's static_root guard, which an edit used to skip:
			// without it one edit could root an ordinary site at "/". Checked
			// when the root changes, so an unrelated edit to a service that
			// predates a stricter rule still goes through.
			if p := cfg.Services[i].Proxy; p != nil && p.StaticRoot != "" &&
				(orig.Proxy == nil || orig.Proxy.StaticRoot != p.StaticRoot) {
				if err := config.ValidateStaticRoot(p); err != nil {
					cfg.Services[i] = orig
					editErr = err
					return
				}
			}

			found = true
			return
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if !found {
		writeJSONError(w, http.StatusNotFound, "Service not found")
		return
	}
	if editErr != nil {
		writeJSONError(w, http.StatusBadRequest, editErr.Error())
		return
	}

	s.syncServices()
	writeJSONOK(w)
}

// DELETE /api/v1/services/delete
func (s *Server) handleAPIDeleteService(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST or DELETE required")
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	var removed bool
	if err := s.updateConfig(func(cfg *config.Config) {
		removed = cfg.RemoveService(req.Name)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		writeJSONError(w, http.StatusNotFound, "Service not found")
		return
	}

	s.syncServices()
	writeJSONOK(w)
}

// POST /api/v1/dns/sync
func (s *Server) handleAPISyncDNS(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if s.dnsSyncBlocked() {
		writeDNSDriftBlocked(w, s)
		return
	}

	var req struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	if req.Domain == "" {
		writeJSONError(w, http.StatusBadRequest, "domain required")
		return
	}

	// Find the service by domain name
	var svc *config.Service
	for i := range s.cfg().Services {
		for _, d := range s.cfg().Services[i].Domains {
			if d == req.Domain {
				svc = &s.cfg().Services[i]
				break
			}
		}
		if svc != nil {
			break
		}
	}

	if svc == nil || svc.ExternalDNS == nil {
		writeJSONError(w, http.StatusNotFound, "Service not found or no external DNS")
		return
	}

	zone := s.cfg().GetZoneForDomain(req.Domain)
	if zone == nil {
		writeJSONError(w, http.StatusNotFound, "No zone found for domain")
		return
	}

	providerCfg := zone.GetDNSProvider()
	if providerCfg == nil {
		writeJSONError(w, http.StatusBadRequest, "No DNS provider configured for zone")
		return
	}

	publicIPs := s.cfg().PublishablePublicIPs(svc)
	if len(publicIPs) == 0 {
		if s.cfg().IsPublicIPStale() {
			writeJSONError(w, http.StatusServiceUnavailable, "Public IP is unknown or stale; cannot publish")
		} else {
			writeJSONError(w, http.StatusBadRequest, "No public IP available")
		}
		return
	}

	provider, err := dns.NewProvider(providerCfg)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Provider error: "+err.Error())
		return
	}

	ttl := 300
	if svc.ExternalDNS.TTL > 0 {
		ttl = svc.ExternalDNS.TTL
	}

	var records []dns.Record
	for _, ip := range publicIPs {
		records = append(records, dns.Record{
			Name:  req.Domain,
			Type:  "A",
			Value: ip,
			TTL:   ttl,
		})
	}

	changed, err := s.newDNSSyncRun().publish(provider, *zone, req.Domain, "A", records)
	if errors.Is(err, errDNSDriftBlocked) {
		writeDNSDriftBlocked(w, s)
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Sync failed: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.DNSSyncResponse{OK: true, Changed: changed})
}

// POST /api/v1/dns/sync-all
//
// Per-instance op (registered via handlePeerInstance, exempt from
// nonPrimaryGuardMiddleware) — see plan/plan.md "External DNS". In a
// multi-peer fleet each peer must be able to publish A records without
// bouncing through the config primary. Two cases:
//
//  1. Service has explicit ExternalDNS.IPs (the round-robin HA case from
//     ce8a872): every peer publishes the same record set, last write wins,
//     converges trivially.
//  2. Service falls back to the peer's own PublicIP: each peer would
//     publish its own IP. This is only correct for single-peer deployments;
//     in a fleet, services that need HA must use case 1.
//
// Either way, the rule from the principles section ("each peer manages only
// its own external resources") is preserved — there is no cross-peer write
// path here, and a non-primary calling sync-all is doing the right thing.
func (s *Server) handleAPISyncAllDNS(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if s.dnsSyncBlocked() {
		writeDNSDriftBlocked(w, s)
		return
	}

	var updated, failed int
	run := s.newDNSSyncRun() // one live-fetch cache for the whole run

	for _, svc := range s.cfg().Services {
		if svc.ExternalDNS == nil {
			continue
		}

		publicIPs := s.cfg().PublishablePublicIPs(&svc)
		if len(publicIPs) == 0 {
			failed++
			continue
		}

		ttl := 300
		if svc.ExternalDNS.TTL > 0 {
			ttl = svc.ExternalDNS.TTL
		}

		for _, domain := range svc.Domains {
			zone := s.cfg().GetZoneForDomain(domain)
			if zone == nil {
				failed++
				continue
			}

			providerCfg := zone.GetDNSProvider()
			if providerCfg == nil {
				failed++
				continue
			}

			provider, err := dns.NewProvider(providerCfg)
			if err != nil {
				failed++
				continue
			}

			var records []dns.Record
			for _, ip := range publicIPs {
				records = append(records, dns.Record{
					Name:  domain,
					Type:  "A",
					Value: ip,
					TTL:   ttl,
				})
			}

			changed, err := run.publish(provider, *zone, domain, "A", records)
			if errors.Is(err, errDNSDriftBlocked) {
				writeDNSDriftBlocked(w, s)
				return // abort the whole run on first drift
			}
			if err != nil {
				failed++
			} else if changed {
				updated++
			}
		}
	}

	// Publish statically-declared zone records (TXT verification, SPF, etc).
	zUpdated, zFailed, err := s.syncZoneRecords(run)
	if errors.Is(err, errDNSDriftBlocked) {
		writeDNSDriftBlocked(w, s)
		return
	}
	updated += zUpdated
	failed += zFailed

	// Drive pending deletions to completion, then adopt whatever is live that
	// hz does not own. Retraction runs after publishing so a record re-declared
	// in the same pass is not deleted right after being written.
	tRetracted, tFailed, err := s.retractTombstones(run)
	if errors.Is(err, errDNSDriftBlocked) {
		writeDNSDriftBlocked(w, s)
		return
	}
	updated += tRetracted
	failed += tFailed

	if _, err := s.ingestObservedRecords(run); err != nil {
		slog.Warn("ingesting observed DNS records failed", "err", err)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.DNSSyncAllResponse{OK: true, Updated: updated, Failed: failed})
}

// POST /api/v1/zones/subzone
func (s *Server) handleAPIAddSubZone(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Zone    string `json:"zone"`
		SubZone string `json:"subzone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	zoneName := req.Zone
	subZone := strings.ToLower(strings.TrimSpace(req.SubZone))

	if zoneName == "" || subZone == "" {
		writeJSONError(w, http.StatusBadRequest, "zone and subzone required")
		return
	}

	// Validate before mutating
	cfg := s.cfg()
	var zoneFound bool
	for i := range cfg.Zones {
		if cfg.Zones[i].Name == zoneName {
			zoneFound = true
			for _, existing := range cfg.Zones[i].SubZones {
				if existing == subZone {
					writeJSONError(w, http.StatusConflict, "Sub-zone already exists")
					return
				}
			}
			if err := cfg.Zones[i].SubZoneDelegationError(subZone); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			break
		}
	}
	if !zoneFound {
		writeJSONError(w, http.StatusNotFound, "Zone not found")
		return
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		for i := range cfg.Zones {
			if cfg.Zones[i].Name == zoneName {
				cfg.Zones[i].SubZones = append(cfg.Zones[i].SubZones, subZone)
				return
			}
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSONOK(w)
}

// POST /api/v1/ssl/request-cert
func (s *Server) handleAPIRequestCert(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Zone string `json:"zone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	zone := s.cfg().GetZone(req.Zone)
	if zone == nil {
		writeJSONError(w, http.StatusNotFound, "Zone not found")
		return
	}

	if zone.SSL == nil || !zone.SSL.Enabled {
		writeJSONError(w, http.StatusBadRequest, "SSL not enabled for this zone")
		return
	}

	var dnsProvider *letsencrypt.DNSProviderConfig
	if providerCfg := zone.GetDNSProvider(); providerCfg != nil {
		dnsProvider = &letsencrypt.DNSProviderConfig{
			Type:               letsencrypt.DNSProviderType(providerCfg.Type),
			AWSAccessKeyID:     providerCfg.AWSAccessKeyID,
			AWSSecretAccessKey: providerCfg.AWSSecretAccessKey,
			AWSRegion:          providerCfg.AWSRegion,
			AWSHostedZoneID:    providerCfg.AWSHostedZoneID,
			AWSProfile:         providerCfg.AWSProfile,
			NamecomUsername:    providerCfg.NamecomUsername,
			NamecomAPIToken:    providerCfg.NamecomAPIToken,
		}
	}

	var extraSANs []string
	for _, subZone := range zone.SubZones {
		if subZone == "" {
			extraSANs = append(extraSANs, zone.Name)
		} else {
			extraSANs = append(extraSANs, subZone+"."+zone.Name)
		}
	}

	err := s.letsencrypt.RequestCertForDomain(letsencrypt.DomainConfig{
		Domain:      "*." + zone.Name,
		ExtraSANs:   extraSANs,
		Email:       zone.SSL.Email,
		DNSProvider: dnsProvider,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Cert request failed: %s", err.Error()))
		return
	}

	writeJSONOK(w)
}

// POST /api/v1/domains/ssl/add
func (s *Server) handleAPIDomainSSLAdd(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.DomainSSLAddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	if req.Domain == "" {
		writeJSONError(w, http.StatusBadRequest, "domain required")
		return
	}

	zone := s.cfg().GetZoneForDomain(req.Domain)
	if zone == nil {
		writeJSONError(w, http.StatusNotFound, "No zone found for domain")
		return
	}

	// Compute the exact SubZone for this domain (not a wildcard)
	// e.g., "alt-redline.example.net" → "alt-redline"
	// e.g., "example.net" → "" (root)
	// e.g., "*.vpn.example.net" → "*.vpn"
	var subZone string
	checkDomain := strings.TrimPrefix(req.Domain, "*.")
	if strings.HasPrefix(req.Domain, "*.") {
		// Preserve wildcard prefix for wildcard domains
		if checkDomain == zone.Name {
			subZone = "*"
		} else {
			subZone = "*." + strings.TrimSuffix(checkDomain, "."+zone.Name)
		}
	} else if checkDomain == zone.Name {
		subZone = ""
	} else {
		subZone = strings.TrimSuffix(checkDomain, "."+zone.Name)
	}

	// Check if SubZone already exists
	for _, existing := range zone.SubZones {
		if existing == subZone {
			writeJSONError(w, http.StatusConflict, "SSL coverage already exists")
			return
		}
	}
	if err := zone.SubZoneDelegationError(subZone); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Add SubZone to the zone
	if err := s.updateConfig(func(cfg *config.Config) {
		for i := range cfg.Zones {
			if cfg.Zones[i].Name == zone.Name {
				cfg.Zones[i].SubZones = append(cfg.Zones[i].SubZones, subZone)
				return
			}
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.syncServices()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.DomainSSLAddResponse{
		OK:      true,
		Zone:    zone.Name,
		SubZone: subZone,
	})
}

// POST /api/v1/domains/ssl/remove
func (s *Server) handleAPIDomainSSLRemove(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.DomainSSLRemoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	if req.Domain == "" {
		writeJSONError(w, http.StatusBadRequest, "domain required")
		return
	}

	zone := s.cfg().GetZoneForDomain(req.Domain)
	if zone == nil {
		writeJSONError(w, http.StatusNotFound, "No zone found for domain")
		return
	}

	// Find which SubZone produces this domain
	// A SubZone expands to: "" → zone.Name, "*" → *.zone.Name, "foo" → foo.zone.Name
	subZone := ""
	subZoneIdx := -1
	for i := range s.cfg().Zones {
		if s.cfg().Zones[i].Name != zone.Name {
			continue
		}
		for j, sz := range s.cfg().Zones[i].SubZones {
			var expanded string
			switch sz {
			case "":
				expanded = zone.Name
			case "*":
				expanded = "*." + zone.Name
			default:
				expanded = sz + "." + zone.Name
			}
			if expanded == req.Domain {
				subZone = sz
				subZoneIdx = j
				break
			}
		}
		break
	}

	if subZoneIdx == -1 {
		// Check if this is a service domain (not a SubZone-derived domain)
		for _, svc := range s.cfg().Services {
			for _, d := range svc.Domains {
				if d == req.Domain {
					writeJSONError(w, http.StatusBadRequest,
						fmt.Sprintf("Domain %s belongs to service %q — remove it from the service instead", req.Domain, svc.Name))
					return
				}
			}
		}
		writeJSONError(w, http.StatusNotFound, "No SubZone found for this domain on zone "+zone.Name)
		return
	}

	// Build the pattern this SubZone covers
	var pattern string
	switch subZone {
	case "":
		pattern = zone.Name
	case "*":
		pattern = "*." + zone.Name
	default:
		pattern = subZone + "." + zone.Name
	}

	// Build remaining patterns (all SubZones except the one being removed)
	var remainingPatterns []string
	for _, sz := range zone.SubZones {
		if sz == subZone {
			continue
		}
		switch sz {
		case "":
			remainingPatterns = append(remainingPatterns, zone.Name)
		case "*":
			remainingPatterns = append(remainingPatterns, "*."+zone.Name)
		default:
			remainingPatterns = append(remainingPatterns, sz+"."+zone.Name)
		}
	}

	// Check if any service domains are covered ONLY by this SubZone pattern.
	// Force skips the check: the caller has confirmed those domains should fall
	// back to plain HTTP.
	var dependentServices []string
	for _, svc := range s.cfg().Services {
		if req.Force {
			break
		}
		for _, domain := range svc.Domains {
			if !domainMatchesPattern(domain, pattern) {
				continue
			}
			// This service domain matches the pattern being removed.
			// Check if any remaining pattern also covers it.
			coveredByOther := false
			for _, rp := range remainingPatterns {
				if domainMatchesPattern(domain, rp) {
					coveredByOther = true
					break
				}
			}
			if !coveredByOther {
				dependentServices = append(dependentServices, svc.Name)
				break // one match per service is enough
			}
		}
	}

	if len(dependentServices) > 0 {
		writeJSONError(w, http.StatusConflict,
			fmt.Sprintf("Cannot remove: services [%s] depend on %s coverage",
				strings.Join(dependentServices, ", "), pattern))
		return
	}

	// Safe to remove: find the zone again and remove the SubZone
	if err := s.updateConfig(func(cfg *config.Config) {
		for i := range cfg.Zones {
			if cfg.Zones[i].Name == zone.Name {
				cfg.Zones[i].SubZones = append(
					cfg.Zones[i].SubZones[:subZoneIdx],
					cfg.Zones[i].SubZones[subZoneIdx+1:]...,
				)
				return
			}
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.syncServices()
	writeJSONOK(w)
}

// POST /api/v1/services/sync
func (s *Server) handleAPITriggerSync(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	started := s.sync.Start()
	if started {
		go s.runSync()
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.TriggerSyncResponse{OK: true, Started: started})
}
