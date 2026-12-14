// Package snow wraps Snowflake connection setup on top of gosnowflake's
// native connections.toml support (~/.snowflake/connections.toml).
package snow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bashfulrobot/snowstorm/internal/credcache"
	"github.com/bashfulrobot/snowstorm/internal/gosnowflake" // also registers the "snowflake" database/sql driver
)

// Env vars read by gosnowflake's internal connections.toml loader.
const (
	envConnectionName = "SNOWFLAKE_DEFAULT_CONNECTION_NAME"
	envHome           = "SNOWFLAKE_HOME"

	// autoConfigDSN is the magic DSN string gosnowflake recognizes to load
	// the named connection from connections.toml instead of parsing a DSN.
	autoConfigDSN = "autoConfig"
)

// Options configures how Connect resolves and opens a Snowflake connection.
type Options struct {
	// ConnectionName selects a named entry from connections.toml
	// ([connections.<name>]). Empty means gosnowflake's own default ("default").
	ConnectionName string

	// Home overrides the directory containing connections.toml.
	// Empty means gosnowflake's own default (~/.snowflake).
	Home string

	// CredentialStore is the resolved credential store mode ("file" or
	// "keychain"; empty means the default, file). See internal/credcache.
	CredentialStore string

	// PingTimeout bounds the initial connectivity check in Connect.
	PingTimeout time.Duration
}

// Connect opens a *sql.DB against Snowflake using a named connection from
// connections.toml, and verifies connectivity with a bounded PingContext.
//
// Auth is whatever the named connection specifies (e.g. authenticator =
// "externalbrowser" opens a browser window for interactive SSO) -- this is
// meant to be run interactively, not from a headless/unattended context.
// "snowstorm login" is the dedicated command for triggering this explicitly.
//
// connections.toml is user-owned config outside this package's control, but
// two of its fields are worth knowing about if browser popups happen more
// often than expected: client_store_temporary_credential (caches the SSO id
// token for authenticator = "externalbrowser") and client_request_mfa_token
// (same idea, for authenticator = "username_password_mfa"). Both default to
// on for Windows/macOS but off for Linux (gosnowflake v2.1.0). Neither
// controls how long the cached token stays valid; that's governed entirely by
// the Snowflake account's server-side auth/session policies, not anything
// client-side.
//
// Where the cached token lives: on Linux gosnowflake itself uses a plain file
// cache (~/.cache/snowflake). On macOS it would use the login keychain, which
// re-prompts for the keychain password because the driver creates the item
// with an empty trusted-app list and recreates it on every expired login.
// So on macOS Connect installs a 0600 file store by default
// (internal/credcache, via the hook in internal/gosnowflake);
// credential_store = "keychain" (config.toml) or
// SNOWSTORM_CREDENTIAL_STORE=keychain opts back into the keychain.
func Connect(ctx context.Context, opts Options) (*sql.DB, error) {
	if err := credcache.Install(opts.CredentialStore); err != nil {
		return nil, fmt.Errorf("snow: %w", err)
	}
	if opts.ConnectionName != "" {
		if err := os.Setenv(envConnectionName, opts.ConnectionName); err != nil {
			return nil, fmt.Errorf("snow: set %s: %w", envConnectionName, err)
		}
	}
	if opts.Home != "" {
		if err := os.Setenv(envHome, opts.Home); err != nil {
			return nil, fmt.Errorf("snow: set %s: %w", envHome, err)
		}
	}

	db, err := sql.Open("snowflake", autoConfigDSN)
	if err != nil {
		return nil, fmt.Errorf("snow: open connection %q: %w", connectionLabel(opts.ConnectionName), err)
	}

	timeout := opts.PingTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if err := pingWithRetry(ctx, db.PingContext, timeout); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("snow: connect %q: %w", connectionLabel(opts.ConnectionName), err)
	}

	return db, nil
}

// errCodeInvalidIDToken is the server's "The provided ID Token is invalid".
const errCodeInvalidIDToken = 390195

// pingWithRetry pings, and pings once more if the server rejected the cached
// SSO ID token. The driver deletes the token on that failure, so the second
// attempt goes to the browser. Each attempt gets its own timeout.
func pingWithRetry(ctx context.Context, ping func(context.Context) error, timeout time.Duration) error {
	attempt := func() error {
		pingCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return ping(pingCtx)
	}

	err := attempt()
	var sfErr *gosnowflake.SnowflakeError
	if errors.As(err, &sfErr) && sfErr.Number == errCodeInvalidIDToken {
		return attempt()
	}
	return err
}

func connectionLabel(name string) string {
	if name == "" {
		return "default"
	}
	return name
}
