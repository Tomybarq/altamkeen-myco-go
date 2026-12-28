// Package auth provides Sanctum-style token authentication, Redis-backed web
// sessions, argon2id password hashing and the Principal carried through every
// request context.
package auth

import (
	"context"
	"slices"

	"github.com/altamkeen/myco/internal/framework/httpx"
)

// Scope values mirror users.scope in the v2 OLTP schema.
const (
	// ScopePlatform marks Bayt Al-Tamkeen operator accounts (association_id NULL).
	ScopePlatform = "platform"
	// ScopeAssociation marks association-owned accounts bound to one tenant.
	ScopeAssociation = "association"
)

// Principal is the authenticated actor for a request. AssociationID scopes
// every tenant-owned query and every analytical query; it is 0 for platform
// operators, whose scope is ScopePlatform.
type Principal struct {
	UserID        int64    `json:"user_id"`
	AssociationID int64    `json:"association_id,omitempty"`
	Scope         string   `json:"scope"`
	Name          string   `json:"name"`
	Email         string   `json:"email"`
	Role          string   `json:"role"`
	Locale        string   `json:"locale"`
	Abilities     []string `json:"abilities,omitempty"`
}

// Can reports whether the principal holds the ability. The "*" ability and the
// owning/admin roles (platform super_admin/platform_admin, association
// assoc_owner/assoc_admin) match everything; otherwise the ability must be
// listed explicitly.
func (p Principal) Can(ability string) bool {
	if slices.Contains(p.Abilities, "*") {
		return true
	}
	switch p.Role {
	case "super_admin", "platform_admin", "assoc_owner", "assoc_admin":
		return true
	}
	return slices.Contains(p.Abilities, ability)
}

// IsPlatform reports whether the principal is a platform operator.
func (p Principal) IsPlatform() bool { return p.Scope == ScopePlatform }

// HasAssociation reports whether the principal is attached to an association.
func (p Principal) HasAssociation() bool { return p.AssociationID > 0 }

type principalKey struct{}

// WithPrincipal stores p in ctx (visible to auth.FromContext and the opaque
// httpx.Principal helper).
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return httpx.WithPrincipal(context.WithValue(ctx, principalKey{}, p), p)
}

// FromContext returns the principal stored by the auth middleware.
func FromContext(ctx context.Context) (Principal, bool) {
	if p, ok := ctx.Value(principalKey{}).(Principal); ok {
		return p, true
	}
	if v, ok := httpx.Principal(ctx); ok {
		if p, ok := v.(Principal); ok {
			return p, true
		}
	}
	return Principal{}, false
}
