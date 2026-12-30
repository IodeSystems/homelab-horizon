package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	ashid "github.com/wildeagency/ashid/go"
)

// Personal API tokens.
//
// The shared admin token authenticated a request without identifying anyone.
// A script using it produced audit lines attributable to "whoever holds the
// token", which is exactly what PCI DSS 8.2.1 exists to prevent — and once the
// shared token is disabled, scripts need some other non-interactive way in.
//
// A personal token is that way in: it belongs to a user, carries their role,
// and every action taken with it names them.

// APITokenPrefix marks hz's personal tokens.
//
// Worth the eight characters: it makes a leaked token greppable in logs and
// repositories, and lets a secret scanner recognise one on sight. It is not a
// security control — the entropy after it is.
const APITokenPrefix = "hz_pat_"

// APIToken is a token's metadata. The token itself exists once, at creation.
type APIToken struct {
	ID         string
	UserID     string
	Name       string
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	LastUsedIP string
	// MFARequired means a valid one-time code must accompany the token on
	// every request. Off by default: unattended use is what tokens are for.
	MFARequired bool
	// AllowedNets, when non-empty, are the only networks the token is accepted
	// from. Empty means anywhere. Fixed at creation, and carried unchanged by
	// a rotation: a token cannot widen its own lock.
	AllowedNets []netip.Prefix
	// NetLockError is set when the stored lock is unreadable; such a token is
	// refused everywhere until revoked.
	NetLockError string
}

// APITokenOptions are the constraints a token is minted with.
type APITokenOptions struct {
	TTL         time.Duration // zero: never expires
	MFARequired bool
	AllowedNets []netip.Prefix // empty: usable from anywhere
}

// ErrTokenExpired distinguishes an expired token from one that never existed,
// so a script's operator gets "your token expired" rather than a bare 401.
var ErrTokenExpired = errors.New("api token expired")

// ErrTokenNetwork is a valid token presented from outside its networks.
var ErrTokenNetwork = errors.New("api token not allowed from this address")

// ParseAllowedNets reads a token's network lock as an operator writes it:
// CIDR prefixes or bare addresses (a bare address is that one host), separated
// by commas or whitespace. The result is canonical (host bits masked, so
// "10.0.0.7/24" is 10.0.0.0/24) and without duplicates. Nothing in, nothing
// out: no lock.
func ParseAllowedNets(spec string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, f := range strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		var p netip.Prefix
		if strings.Contains(f, "/") {
			var err error
			if p, err = netip.ParsePrefix(f); err != nil {
				return nil, fmt.Errorf("%q is not a network (want e.g. 192.168.1.0/24): %w", f, err)
			}
		} else {
			a, err := netip.ParseAddr(f)
			if err != nil {
				return nil, fmt.Errorf("%q is not an address or a network: %w", f, err)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p = p.Masked()
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("%q: write an IPv4 network as IPv4", f)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// encodeNets is the column's value: NULL for no lock, never "".
func encodeNets(nets []netip.Prefix) any {
	if len(nets) == 0 {
		return nil
	}
	parts := make([]string, len(nets))
	for i, n := range nets {
		parts[i] = n.String()
	}
	return strings.Join(parts, ",")
}

// decodeNets reads the column back. A stored lock that does not parse to at
// least one network is an error, never "no lock": an unreadable restriction
// read as none would turn a corrupted row into a token usable from anywhere.
func decodeNets(col sql.NullString) ([]netip.Prefix, error) {
	if !col.Valid {
		return nil, nil
	}
	nets, err := ParseAllowedNets(col.String)
	if err == nil && len(nets) == 0 {
		err = fmt.Errorf("empty network lock")
	}
	if err != nil {
		return nil, fmt.Errorf("token network lock unreadable (%q): %w", col.String, err)
	}
	return nets, nil
}

// AllowsFrom reports whether the token may be used from ip. A locked token
// refuses an address it cannot parse, including none at all.
func (t *APIToken) AllowsFrom(ip string) bool {
	if len(t.AllowedNets) == 0 {
		return true
	}
	return AddrInNets(t.AllowedNets, ip)
}

// AddrInNets reports whether ip falls in one of nets. An address that does not
// parse, including none at all, is in no network; so is anything when nets is
// empty — whether empty means "no lock" is the caller's decision, not this one.
func AddrInNets(nets []netip.Prefix, ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap() // ::ffff:10.0.0.1 is 10.0.0.1
	for _, n := range nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// CreateAPIToken issues a token for a user and returns the raw value, which is
// the only time it exists outside the caller: the database keeps a SHA-256.
//
// ttl of zero means it never expires — see the migration for why that is the
// default rather than a 90-day rotation.
func (d *DB) CreateAPIToken(ctx context.Context, userID, name string, ttl time.Duration, mfaRequired bool) (token string, t *APIToken, err error) {
	return d.CreateAPITokenWith(ctx, userID, name, APITokenOptions{TTL: ttl, MFARequired: mfaRequired})
}

// CreateAPITokenWith is CreateAPIToken with every constraint a token can carry.
func (d *DB) CreateAPITokenWith(ctx context.Context, userID, name string, o APITokenOptions) (token string, t *APIToken, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, fmt.Errorf("a token needs a name, so it can be recognised later")
	}

	var expires *time.Time
	if o.TTL > 0 {
		e := time.Now().Add(o.TTL)
		expires = &e
	}
	t = &APIToken{UserID: userID, Name: name, ExpiresAt: expires,
		MFARequired: o.MFARequired, AllowedNets: o.AllowedNets}
	token, err = insertAPIToken(ctx, d, t)
	if err != nil {
		return "", nil, err
	}
	return token, t, nil
}

// insertAPIToken writes a fresh token carrying t's owner, name and
// constraints, filling in t's ID and CreatedAt. Shared by creation and
// rotation, so a rotated token cannot miss a constraint a new one would get.
func insertAPIToken(ctx context.Context, x interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, t *APIToken) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate api token: %w", err)
	}
	token := APITokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	t.ID = ashid.New("pat")
	t.CreatedAt = time.Now()
	_, err := x.ExecContext(ctx, `
		INSERT INTO api_tokens (id, token_hash, user_id, name, expires_at, mfa_required, allowed_nets)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.ID, hashToken(token), t.UserID, t.Name, t.ExpiresAt, t.MFARequired, encodeNets(t.AllowedNets))
	if err != nil {
		return "", fmt.Errorf("create api token: %w", err)
	}
	return token, nil
}

// RotateAPIToken replaces a live token with a new one in one transaction: same
// owner, name, expiry, code requirement and network lock, and the old one is
// revoked. The expiry is kept, not restarted, so rotating cannot stretch a
// token's life; nor can it change a constraint, which takes the owner signed
// in. Two rotations racing: the second finds the old token revoked and gets
// ErrNotFound.
func (d *DB) RotateAPIToken(ctx context.Context, old *APIToken) (string, *APIToken, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		time.Now(), old.ID, old.UserID)
	if err != nil {
		return "", nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil, ErrNotFound
	}
	next := &APIToken{UserID: old.UserID, Name: old.Name, ExpiresAt: old.ExpiresAt,
		MFARequired: old.MFARequired, AllowedNets: old.AllowedNets}
	token, err := insertAPIToken(ctx, tx, next)
	if err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return token, next, nil
}

// LookupAPIToken resolves a raw token to its user.
//
// Does not slide any window: unlike a session, a token is a credential rather
// than a login, and an idle timeout on a deploy key would mean the pipeline
// that runs nightly stops working. last_used is recorded for the operator's
// benefit, not as an expiry input.
func (d *DB) LookupAPIToken(ctx context.Context, token, ip string) (*User, *APIToken, error) {
	if token == "" {
		return nil, nil, ErrNotFound
	}

	var t APIToken
	var expires, lastUsed sql.NullTime
	var lastIP, nets sql.NullString
	err := d.QueryRowContext(ctx, `
		SELECT id, user_id, name, created_at, expires_at, last_used_at, last_used_ip, mfa_required, allowed_nets
		FROM api_tokens
		WHERE token_hash = ? AND revoked_at IS NULL`,
		hashToken(token)).Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &expires, &lastUsed, &lastIP,
		&t.MFARequired, &nets)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	} else if err != nil {
		return nil, nil, err
	}
	if expires.Valid {
		t.ExpiresAt = &expires.Time
	}
	if lastUsed.Valid {
		t.LastUsedAt = &lastUsed.Time
	}
	t.LastUsedIP = lastIP.String

	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return nil, nil, ErrTokenExpired
	}
	if t.AllowedNets, err = decodeNets(nets); err != nil {
		return nil, nil, err
	}
	// Before last_used is written: a refused address is not a use, and
	// recording it would let a stolen token's holder overwrite the field the
	// owner reads to see where the token is really used.
	if !t.AllowsFrom(ip) {
		return nil, nil, ErrTokenNetwork
	}

	user, err := d.UserByID(ctx, t.UserID)
	if err != nil {
		return nil, nil, err
	}
	// A disabled account's tokens stop working with it. Otherwise disabling
	// someone's access would leave their automation running as them.
	if user.DisabledAt != nil {
		return nil, nil, ErrNotFound
	}

	// Best effort: the request is already authorised, and failing it because a
	// bookkeeping write failed would be the wrong trade.
	_, _ = d.ExecContext(ctx,
		`UPDATE api_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`,
		time.Now(), nullString(ip), t.ID)

	return user, &t, nil
}

// ListAPITokens returns a user's tokens, newest first. Revoked ones are not
// returned: the list is for deciding what to revoke next, not a history.
func (d *DB) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	return d.liveAPITokens(ctx, `user_id = ?`, userID)
}

// APITokensByName returns the user's live tokens carrying this name.
//
// A slice rather than one token because a name is NOT unique: the schema has no
// index over (user_id, name) and creation does not look for a clash, so the same
// name can legitimately name two credentials — a key rotated by minting the
// replacement before retiring the original does exactly that. A caller naming a
// token by name therefore has to handle "more than one", and the only honest way
// to hand it that decision is to give it every match.
//
// Matching is exact, including case: the name is an operator's own label, not an
// identity like a username, and quietly revoking "CI-Deploy" because someone
// asked for "ci-deploy" is a guess about which credential they meant.
func (d *DB) APITokensByName(ctx context.Context, userID, name string) ([]APIToken, error) {
	return d.liveAPITokens(ctx, `user_id = ? AND name = ?`, userID, strings.TrimSpace(name))
}

// liveAPITokens is the one reader of unrevoked tokens; every caller differs only
// in its filter, so the scan (and the NULL handling it gets right) exists once.
func (d *DB) liveAPITokens(ctx context.Context, where string, args ...any) ([]APIToken, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT id, user_id, name, created_at, expires_at, last_used_at, last_used_ip, mfa_required, allowed_nets
		FROM api_tokens
		WHERE `+where+` AND revoked_at IS NULL
		ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []APIToken
	for rows.Next() {
		var t APIToken
		var expires, lastUsed sql.NullTime
		var lastIP, nets sql.NullString
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt,
			&expires, &lastUsed, &lastIP, &t.MFARequired, &nets); err != nil {
			return nil, err
		}
		// Listed anyway, with the fault: the list is where its owner goes to
		// revoke it. Lookup refuses the token (see decodeNets).
		if n, err := decodeNets(nets); err != nil {
			t.NetLockError = err.Error()
		} else {
			t.AllowedNets = n
		}
		if expires.Valid {
			t.ExpiresAt = &expires.Time
		}
		if lastUsed.Valid {
			t.LastUsedAt = &lastUsed.Time
		}
		t.LastUsedIP = lastIP.String
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken revokes one token belonging to a user.
//
// Scoped by user rather than by id alone so a request cannot revoke someone
// else's token by guessing an identifier.
func (d *DB) RevokeAPIToken(ctx context.Context, userID, id string) error {
	res, err := d.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		time.Now(), id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
