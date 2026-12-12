package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// Role is an account's authorization level. Roles are ordered: owner > admin > viewer.
type Role string

const (
	// RoleViewer can read every dashboard and manage only its own alert state.
	RoleViewer Role = "viewer"
	// RoleAdmin can also change devices, settings and trigger collections or scans.
	RoleAdmin Role = "admin"
	// RoleOwner can also write to the router, delete devices forever and export backups.
	RoleOwner Role = "owner"
)

// ErrInvalidRole is returned when a role name is not owner, admin or viewer.
var ErrInvalidRole = errors.New("role must be one of owner, admin or viewer")

// ParseRole validates a role name.
func ParseRole(value string) (Role, error) {
	switch role := Role(value); role {
	case RoleOwner, RoleAdmin, RoleViewer:
		return role, nil
	}
	return "", ErrInvalidRole
}

// rank orders roles; unknown roles rank zero so that they are denied everything.
func (r Role) rank() int {
	switch r {
	case RoleViewer:
		return 1
	case RoleAdmin:
		return 2
	case RoleOwner:
		return 3
	}
	return 0
}

// Allows reports whether an account with role r may use something that requires minimum.
func (r Role) Allows(minimum Role) bool {
	return r.rank() > 0 && minimum.rank() > 0 && r.rank() >= minimum.rank()
}

type User struct {
	Username  string
	Role      Role
	Disabled  bool
	CreatedAt time.Time
}

type AuthenticatedUser struct {
	Username    string
	AuthVersion int64
	Role        Role
}

// SessionUser is the per-request account state used to validate a session.
type SessionUser struct {
	AuthVersion int64
	Role        Role
}

func (s *Store) CreateUser(ctx context.Context, username, password string, role Role) error {
	if _, err := ParseRole(string(role)); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if _, err := s.db.Exec(ctx, `
		insert into app_users (username,password_hash,role)
		values ($1,$2,$3)`, username, string(hash), string(role)); err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23505" {
			return fmt.Errorf("user %q already exists", username)
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.Query(ctx, `
		select
			username,
			role,
			disabled_at is not null,
			created_at
		from app_users
		order by username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var user User
		if err := rows.Scan(&user.Username, &user.Role, &user.Disabled, &user.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

func (s *Store) DisableUser(ctx context.Context, username string) error {
	result, err := s.db.Exec(ctx, `
		update app_users
		set disabled_at=now(),
			auth_version=auth_version+1,
			updated_at=now()
		where username=$1`, username)
	if err != nil {
		return fmt.Errorf("disable user: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("user %q does not exist", username)
	}
	return nil
}

// SetUserRole changes an account's role. Sessions load the role on every request, so the
// change applies at once without signing the user out.
func (s *Store) SetUserRole(ctx context.Context, username string, role Role) error {
	if _, err := ParseRole(string(role)); err != nil {
		return err
	}
	result, err := s.db.Exec(ctx, `
		update app_users
		set role=$2,
			updated_at=now()
		where username=$1`, username, string(role))
	if err != nil {
		return fmt.Errorf("set user role: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("user %q does not exist", username)
	}
	return nil
}

func (s *Store) ResetUserPassword(ctx context.Context, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	result, err := s.db.Exec(ctx, `
		update app_users
		set password_hash=$2,
			auth_version=auth_version+1,
			updated_at=now()
		where username=$1`, username, string(hash))
	if err != nil {
		return fmt.Errorf("reset user password: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("user %q does not exist", username)
	}
	return nil
}

func (s *Store) AuthenticateUser(ctx context.Context, username, password string) (AuthenticatedUser, bool, error) {
	var hash string
	var authVersion int64
	var role Role
	err := s.db.QueryRow(ctx, `
		select password_hash,auth_version,role
		from app_users
		where username=$1
			and disabled_at is null`, username).Scan(&hash, &authVersion, &role)
	if isNoRows(err) {
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$7EqJtq98hPqEX7fNZaFWoO5E5IarK7D3lRjsIcyVbYClLTH7YYTGu"), []byte(password))
		return AuthenticatedUser{}, false, nil
	}
	if err != nil {
		return AuthenticatedUser{}, false, fmt.Errorf("load login user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return AuthenticatedUser{}, false, nil
	}
	return AuthenticatedUser{Username: username, AuthVersion: authVersion, Role: role}, true, nil
}

// SessionUserState loads the auth version and role of an enabled account. It runs on every
// authenticated request, so disabling an account or changing its role takes effect at once.
// The boolean is false when the account does not exist or is disabled.
func (s *Store) SessionUserState(ctx context.Context, username string) (SessionUser, bool, error) {
	var user SessionUser
	err := s.db.QueryRow(ctx, `
		select auth_version,role
		from app_users
		where username=$1
			and disabled_at is null`, username).Scan(&user.AuthVersion, &user.Role)
	if isNoRows(err) {
		return SessionUser{}, false, nil
	}
	if err != nil {
		return SessionUser{}, false, fmt.Errorf("load session user: %w", err)
	}
	return user, true, nil
}
