package gosmo

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/go-mssqldb/msdsn"
)

func TestApplyDefaults(t *testing.T) {
	var opts ConnectionOptions
	applyDefaults(&opts)

	if opts.ConnectTimeout != 30*time.Second {
		t.Errorf("ConnectTimeout = %v, want 30s", opts.ConnectTimeout)
	}
	if opts.ApplicationName != "gosmo" {
		t.Errorf("ApplicationName = %q, want gosmo", opts.ApplicationName)
	}
	if opts.Database != "master" {
		t.Errorf("Database = %q, want master", opts.Database)
	}
	if opts.MaxIdleConns != 2 {
		t.Errorf("MaxIdleConns = %d, want 2", opts.MaxIdleConns)
	}
	if opts.ConnMaxIdleTime != 5*time.Minute {
		t.Errorf("ConnMaxIdleTime = %v, want 5m", opts.ConnMaxIdleTime)
	}
}

func TestApplyDefaultsDoesNotOverwriteExplicitValues(t *testing.T) {
	opts := ConnectionOptions{
		ConnectTimeout:  5 * time.Second,
		ApplicationName: "myapp",
		Database:        "mydb",
		MaxIdleConns:    10,
		ConnMaxIdleTime: 90 * time.Second,
	}
	applyDefaults(&opts)

	if opts.ConnectTimeout != 5*time.Second {
		t.Errorf("ConnectTimeout = %v, want 5s", opts.ConnectTimeout)
	}
	if opts.ApplicationName != "myapp" {
		t.Errorf("ApplicationName = %q, want myapp", opts.ApplicationName)
	}
	if opts.Database != "mydb" {
		t.Errorf("Database = %q, want mydb", opts.Database)
	}
	if opts.MaxIdleConns != 10 {
		t.Errorf("MaxIdleConns = %d, want 10", opts.MaxIdleConns)
	}
	if opts.ConnMaxIdleTime != 90*time.Second {
		t.Errorf("ConnMaxIdleTime = %v, want 90s", opts.ConnMaxIdleTime)
	}
}

func TestBuildDSNRequiresServer(t *testing.T) {
	_, _, err := buildDSN(ConnectionOptions{})
	if err == nil {
		t.Fatal("buildDSN with no Server: want error, got nil")
	}
}

func TestBuildDSNSQLServerAuth(t *testing.T) {
	dsn, driver, err := buildDSN(ConnectionOptions{
		Server:   "localhost:1433",
		Database: "mydb",
		Auth:     AuthSQLServer,
		User:     "sa",
		Password: "p@ss",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	if driver != "sqlserver" {
		t.Errorf("driver = %q, want sqlserver", driver)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.Scheme != "sqlserver" || u.Host != "localhost:1433" {
		t.Errorf("scheme/host = %q/%q, want sqlserver/localhost:1433", u.Scheme, u.Host)
	}
	if user := u.User.Username(); user != "sa" {
		t.Errorf("user = %q, want sa", user)
	}
	if pw, _ := u.User.Password(); pw != "p@ss" {
		t.Errorf("password = %q, want p@ss", pw)
	}
	if got := u.Query().Get("database"); got != "mydb" {
		t.Errorf("database = %q, want mydb", got)
	}
}

func TestParseServerAddress(t *testing.T) {
	cases := []struct {
		server       string
		wantHost     string
		wantInstance string
		wantPort     int
	}{
		{"myserver", "myserver", "", 0},
		{"myserver:1433", "myserver", "", 1433},
		{"myserver,1434", "myserver", "", 1434},
		{`myserver\SQLEXPRESS`, "myserver", "SQLEXPRESS", 0},
		{`myserver\SQLEXPRESS,1434`, "myserver", "SQLEXPRESS", 1434},
		{"10.0.0.5:1500", "10.0.0.5", "", 1500},
		// A bare IPv6 literal: no colon in it is a port separator.
		{"fe80::1", "fe80::1", "", 0},
		{"2001:db8::5", "2001:db8::5", "", 0},
		{"::1", "::1", "", 0},
		{"[fe80::1]", "[fe80::1]", "", 0},
		{"[fe80::1]:1500", "[fe80::1]", "", 1500},
		{"fe80::1,1500", "fe80::1", "", 1500},
		{`fe80::1\SQLEXPRESS,1500`, "fe80::1", "SQLEXPRESS", 1500},
		// The Azure Portal's form: a tcp: prefix is dropped (S10); the
		// protocols that cannot be dialled are left for dsnHost to refuse.
		{"tcp:x.database.windows.net,1433", "x.database.windows.net", "", 1433},
		{`Tcp:myserver\SQLEXPRESS`, "myserver", "SQLEXPRESS", 0},
		{"tcp:1433", "tcp", "", 1433},
		// Out-of-range numbers parse; dsnHost refuses them. A signed or
		// non-digit suffix is no port and stays in the host.
		{"host,99999", "host", "", 99999},
		{"host,-5", "host,-5", "", 0},
		{"host:+1500", "host:+1500", "", 0},
		{`host\i,-5`, "host", "i,-5", 0},
	}
	for _, c := range cases {
		host, instance, port := ParseServerAddress(c.server)
		if host != c.wantHost || instance != c.wantInstance || port != c.wantPort {
			t.Errorf("ParseServerAddress(%q) = (%q, %q, %d), want (%q, %q, %d)",
				c.server, host, instance, port, c.wantHost, c.wantInstance, c.wantPort)
		}
	}
}

// TestBuildDSNNamedInstance pins down that a named instance travels as a
// URL path segment (host:port/instance): putting the literal backslash in
// url.URL's Host percent-escapes it, and go-mssqldb's own DSN parser then
// rejects it outright with "invalid URL escape".
func TestBuildDSNNamedInstance(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server: `myserver\SQLEXPRESS`,
		Auth:   AuthSQLServer,
		User:   "sa", Password: "p@ss",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.Host != "myserver" {
		t.Errorf("Host = %q, want myserver", u.Host)
	}
	if u.Path != "/SQLEXPRESS" {
		t.Errorf("Path = %q, want /SQLEXPRESS", u.Path)
	}
}

// TestBuildDSNCommaPort pins support for the SQL-Server-native
// "host,port" address form (as opposed to the URL-native "host:port",
// which already worked).
func TestBuildDSNCommaPort(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: "myserver,1434", Auth: AuthSQLServer})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.Host != "myserver:1434" {
		t.Errorf("Host = %q, want myserver:1434", u.Host)
	}
}

// TestBuildDSNNamedInstanceWithPort pins the combined "host\instance,port"
// form.
func TestBuildDSNNamedInstanceWithPort(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: `myserver\SQLEXPRESS,1434`, Auth: AuthSQLServer})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.Host != "myserver:1434" {
		t.Errorf("Host = %q, want myserver:1434", u.Host)
	}
	if u.Path != "/SQLEXPRESS" {
		t.Errorf("Path = %q, want /SQLEXPRESS", u.Path)
	}
}

// TestBuildDSNNamedInstanceRoundTripsThroughDriver feeds the DSN all the
// way through go-mssqldb's own msdsn.Parse — the parser a raw backslash
// fails in, either erroring on "invalid URL escape %5C" or, for the
// comma-port form, dialing a hostname with a literal comma in it —
// confirming the driver resolves host/instance/port as SSMS's "Server
// name" field would.
func TestBuildDSNNamedInstanceRoundTripsThroughDriver(t *testing.T) {
	cases := []struct {
		name         string
		server       string
		wantHost     string
		wantInstance string
		wantPort     uint64
	}{
		{"plain host", "myserver", "myserver", "", 0},
		{"host:port", "myserver:1433", "myserver", "", 1433},
		{"host,port", "myserver,1434", "myserver", "", 1434},
		{"host\\instance", `myserver\SQLEXPRESS`, "myserver", "SQLEXPRESS", 0},
		{"host\\instance,port", `myserver\SQLEXPRESS,1434`, "myserver", "SQLEXPRESS", 1434},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dsn, _, err := buildDSN(ConnectionOptions{Server: c.server, Auth: AuthSQLServer, User: "sa", Password: "p@ss"})
			if err != nil {
				t.Fatalf("buildDSN: %v", err)
			}
			cfg, err := msdsn.Parse(dsn)
			if err != nil {
				t.Fatalf("msdsn.Parse(%q): %v", dsn, err)
			}
			if cfg.Host != c.wantHost {
				t.Errorf("Host = %q, want %q", cfg.Host, c.wantHost)
			}
			if cfg.Instance != c.wantInstance {
				t.Errorf("Instance = %q, want %q", cfg.Instance, c.wantInstance)
			}
			if cfg.Port != c.wantPort {
				t.Errorf("Port = %d, want %d", cfg.Port, c.wantPort)
			}
		})
	}
}

func TestBuildDSNSQLServerAuthNoCredentials(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: "localhost", Auth: AuthSQLServer})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.User != nil {
		t.Errorf("User = %v, want nil (no credentials supplied)", u.User)
	}
}

func TestBuildDSNWindowsAuth(t *testing.T) {
	dsn, driver, err := buildDSN(ConnectionOptions{
		Server: "localhost",
		Auth:   AuthWindows,
		User:   `DOMAIN\user`,
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	if driver != "sqlserver" {
		t.Errorf("driver = %q, want sqlserver", driver)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if user := u.User.Username(); user != `DOMAIN\user` {
		t.Errorf("user = %q, want DOMAIN\\user", user)
	}
	if _, hasPW := u.User.Password(); hasPW {
		t.Error("Windows auth DSN should never carry a password")
	}
}

func TestBuildDSNWindowsAuthNoUser(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: "localhost", Auth: AuthWindows})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if u.User != nil {
		t.Errorf("User = %v, want nil", u.User)
	}
}

// withGOOS pins the platform buildDSN sees, so the AuthWindows path can be
// exercised deterministically regardless of where the test runs.
func withGOOS(t *testing.T, os string) {
	t.Helper()
	orig := goos
	goos = os
	t.Cleanup(func() { goos = orig })
}

func TestBuildDSNWindowsAuthKerberosOnNonWindows(t *testing.T) {
	withGOOS(t, "linux")
	dsn, driver, err := buildDSN(ConnectionOptions{Server: "sql.contoso.com", Auth: AuthWindows})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	if driver != "sqlserver" {
		t.Errorf("driver = %q, want sqlserver", driver)
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatalf("msdsn.Parse(%q): %v", dsn, err)
	}
	if got := cfg.Parameters["authenticator"]; got != "krb5" {
		t.Errorf("authenticator = %q, want krb5", got)
	}
}

func TestBuildDSNWindowsAuthSSPIOnWindows(t *testing.T) {
	withGOOS(t, "windows")
	dsn, _, err := buildDSN(ConnectionOptions{Server: "sql.contoso.com", Auth: AuthWindows})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if _, ok := u.Query()["authenticator"]; ok {
		t.Error("Windows SSPI path should not set authenticator=krb5")
	}
}

func TestBuildDSNWindowsAuthKerberosExplicitOnWindows(t *testing.T) {
	withGOOS(t, "windows")
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:   "sql.contoso.com",
		Auth:     AuthWindows,
		Kerberos: KerberosOptions{Realm: "CONTOSO.COM"},
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("authenticator"); got != "krb5" {
		t.Errorf("authenticator = %q, want krb5 (explicit Kerberos on Windows)", got)
	}
	if got := u.Query().Get("krb5-realm"); got != "CONTOSO.COM" {
		t.Errorf("krb5-realm = %q, want CONTOSO.COM", got)
	}
}

func TestBuildDSNKerberosUserPassword(t *testing.T) {
	withGOOS(t, "linux")
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:   "sql.contoso.com",
		Auth:     AuthWindows,
		User:     "svc",
		Password: "p@ss",
		Kerberos: KerberosOptions{Realm: "CONTOSO.COM", ConfigFile: "/etc/krb5.conf"},
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatalf("msdsn.Parse(%q): %v", dsn, err)
	}
	if cfg.User != "svc" || cfg.Password != "p@ss" {
		t.Errorf("user/password = %q/%q, want svc/p@ss", cfg.User, cfg.Password)
	}
	if got := cfg.Parameters["krb5-realm"]; got != "CONTOSO.COM" {
		t.Errorf("krb5-realm = %q, want CONTOSO.COM", got)
	}
	if got := cfg.Parameters["krb5-configfile"]; got != "/etc/krb5.conf" {
		t.Errorf("krb5-configfile = %q, want /etc/krb5.conf", got)
	}
}

func TestBuildDSNServerSPN(t *testing.T) {
	withGOOS(t, "linux")
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:    "sql.contoso.com",
		Auth:      AuthWindows,
		ServerSPN: "MSSQLSvc/sql.contoso.com:1433",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatalf("msdsn.Parse(%q): %v", dsn, err)
	}
	if cfg.ServerSPN != "MSSQLSvc/sql.contoso.com:1433" {
		t.Errorf("ServerSPN = %q, want MSSQLSvc/sql.contoso.com:1433", cfg.ServerSPN)
	}
}

// TestBuildConnectorKerberosRegistered proves the krb5 provider is registered
// (via the blank import in kerberos.go): building a connector for an
// AuthWindows Kerberos DSN must succeed rather than fail with "provider krb5
// not found".
func TestBuildConnectorKerberosRegistered(t *testing.T) {
	withGOOS(t, "linux")
	opts := ConnectionOptions{Server: "sql.contoso.com", Auth: AuthWindows}
	applyDefaults(&opts)
	if _, err := buildConnector(opts); err != nil {
		t.Fatalf("buildConnector: %v", err)
	}
}

func TestBuildDSNEntraDefault(t *testing.T) {
	dsn, driver, err := buildDSN(ConnectionOptions{
		Server: "myserver.database.windows.net",
		Auth:   AuthEntraDefault,
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	if driver != "azuresql" {
		t.Errorf("driver = %q, want azuresql", driver)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", dsn, err)
	}
	if got := u.Query().Get("fedauth"); got != "ActiveDirectoryDefault" {
		t.Errorf("fedauth = %q, want ActiveDirectoryDefault", got)
	}
}

func TestBuildDSNEntraMSIWithClientID(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:   "myserver.database.windows.net",
		Auth:     AuthEntraMSI,
		ClientID: "client-123",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("user id"); got != "client-123" {
		t.Errorf(`"user id" = %q, want client-123`, got)
	}
}

func TestBuildDSNEntraServicePrincipalWithTenant(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:   "myserver.database.windows.net",
		Auth:     AuthEntraServicePrincipal,
		User:     "app-client-id",
		TenantID: "tenant-id",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("user id"); got != "app-client-id@tenant-id" {
		t.Errorf(`"user id" = %q, want app-client-id@tenant-id`, got)
	}
	if got := u.Query().Get("password"); got != "secret" {
		t.Errorf("password = %q, want secret", got)
	}
}

func TestBuildDSNEntraServicePrincipalWithCert(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:             "myserver.database.windows.net",
		Auth:               AuthEntraServicePrincipal,
		User:               "app-client-id",
		ClientCertPath:     "/path/to/cert.pfx",
		ClientCertPassword: "certpw",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("clientcertpath"); got != "/path/to/cert.pfx" {
		t.Errorf("clientcertpath = %q, want /path/to/cert.pfx", got)
	}
	if got := u.Query().Get("password"); got != "certpw" {
		t.Errorf("password = %q, want certpw (cert password)", got)
	}
}

func TestBuildDSNEntraServicePrincipalAccessTokenRequiresToken(t *testing.T) {
	_, _, err := buildDSN(ConnectionOptions{
		Server: "myserver.database.windows.net",
		Auth:   AuthEntraServicePrincipalAccessToken,
	})
	if err == nil {
		t.Fatal("want error when AccessToken is empty, got nil")
	}
}

func TestBuildDSNEntraServicePrincipalAccessToken(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:      "myserver.database.windows.net",
		Auth:        AuthEntraServicePrincipalAccessToken,
		AccessToken: "tok-abc",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("password"); got != "tok-abc" {
		t.Errorf("password = %q, want tok-abc", got)
	}
}

func TestBuildDSNEntraPassword(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{
		Server:   "myserver.database.windows.net",
		Auth:     AuthEntraPassword,
		User:     "user@tenant.onmicrosoft.com",
		Password: "pw",
	})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("user id"); got != "user@tenant.onmicrosoft.com" {
		t.Errorf(`"user id" = %q, want user@tenant.onmicrosoft.com`, got)
	}
	if got := u.Query().Get("password"); got != "pw" {
		t.Errorf("password = %q, want pw", got)
	}
}

func TestBuildDSNUnsupportedAuthMethod(t *testing.T) {
	_, _, err := buildDSN(ConnectionOptions{Server: "localhost", Auth: AuthMethod(1000)})
	if err == nil {
		t.Fatal("want error for an out-of-range Entra AuthMethod, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported auth method") {
		t.Errorf("err = %q, want it to mention 'unsupported auth method'", err.Error())
	}
}

func TestBuildDSNTrustServerCertificateOmittedWhenFalse(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: "localhost", TrustServerCertificate: false})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if _, ok := u.Query()["TrustServerCertificate"]; ok {
		t.Error("TrustServerCertificate should be omitted from the DSN when false")
	}
}

func TestBuildDSNTrustServerCertificateSetWhenTrue(t *testing.T) {
	dsn, _, err := buildDSN(ConnectionOptions{Server: "localhost", TrustServerCertificate: true})
	if err != nil {
		t.Fatalf("buildDSN: %v", err)
	}
	u, _ := url.Parse(dsn)
	if got := u.Query().Get("TrustServerCertificate"); got != "true" {
		t.Errorf("TrustServerCertificate = %q, want true", got)
	}
}

func TestBaseDSN(t *testing.T) {
	dsn, err := baseDSN(ConnectionOptions{
		Server:          `myserver\SQLEXPRESS,1434`,
		Database:        "mydb",
		ApplicationName: "gosmo",
		Auth:            AuthEntraServicePrincipalAccessToken, // must be ignored
	})
	if err != nil {
		t.Fatalf("baseDSN: %v", err)
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatalf("msdsn.Parse(%q): %v", dsn, err)
	}
	if cfg.Host != "myserver" || cfg.Instance != "SQLEXPRESS" || cfg.Port != 1434 {
		t.Errorf("host/instance/port = %q/%q/%d, want myserver/SQLEXPRESS/1434", cfg.Host, cfg.Instance, cfg.Port)
	}
	if cfg.Database != "mydb" {
		t.Errorf("Database = %q, want mydb", cfg.Database)
	}
	u, _ := url.Parse(dsn)
	if u.User != nil {
		t.Errorf("User = %v, want nil (no auth in base DSN)", u.User)
	}
	if _, ok := u.Query()["fedauth"]; ok {
		t.Error("base DSN should carry no fedauth parameter")
	}
}

func TestBaseDSNRequiresServer(t *testing.T) {
	if _, err := baseDSN(ConnectionOptions{}); err == nil {
		t.Fatal("want error for empty Server, got nil")
	}
}

func TestBuildConnectorClassic(t *testing.T) {
	opts := ConnectionOptions{Server: "localhost", Auth: AuthSQLServer, User: "sa", Password: "p"}
	applyDefaults(&opts)
	c, err := buildConnector(opts)
	if err != nil {
		t.Fatalf("buildConnector: %v", err)
	}
	if c == nil {
		t.Fatal("connector is nil")
	}
}

func TestBuildConnectorEntra(t *testing.T) {
	opts := ConnectionOptions{Server: "myserver.database.windows.net", Auth: AuthEntraDefault}
	applyDefaults(&opts)
	c, err := buildConnector(opts)
	if err != nil {
		t.Fatalf("buildConnector: %v", err)
	}
	if c == nil {
		t.Fatal("connector is nil")
	}
}

// TestBuildConnectorAccessTokenProviderPrecedence proves the token-provider
// path wins over Auth/AccessToken: an Entra access-token method that would
// otherwise require AccessToken builds fine when a provider is supplied,
// because it routes through the base (no-fedauth) DSN instead.
func TestBuildConnectorAccessTokenProviderPrecedence(t *testing.T) {
	opts := ConnectionOptions{
		Server:              "myserver.database.windows.net",
		Auth:                AuthEntraServicePrincipalAccessToken,
		AccessTokenProvider: func(context.Context) (string, error) { return "tok", nil },
	}
	applyDefaults(&opts)
	c, err := buildConnector(opts)
	if err != nil {
		t.Fatalf("buildConnector: %v", err)
	}
	if c == nil {
		t.Fatal("connector is nil")
	}
}

func TestBuildConnectorSessionInitSQL(t *testing.T) {
	opts := ConnectionOptions{Server: "localhost", Auth: AuthSQLServer, SessionInitSQL: "SET ARITHABORT ON"}
	applyDefaults(&opts)
	c, err := buildConnector(opts)
	if err != nil {
		t.Fatalf("buildConnector: %v", err)
	}
	if c.SessionInitSQL != "SET ARITHABORT ON" {
		t.Errorf("SessionInitSQL = %q, want %q", c.SessionInitSQL, "SET ARITHABORT ON")
	}
}

func TestBuildConnectorInvalidServer(t *testing.T) {
	if _, err := buildConnector(ConnectionOptions{}); err == nil {
		t.Fatal("want error for empty Server, got nil")
	}
}

func TestBuildCreateDatabaseStatement(t *testing.T) {
	cases := []struct {
		name string
		opts *CreateDatabaseRequest
		want string
	}{
		{
			name: "nil opts — bare create, unchanged from before file support existed",
			opts: &CreateDatabaseRequest{},
			want: "CREATE DATABASE [SalesDW]",
		},
		{
			name: "collation only",
			opts: &CreateDatabaseRequest{Collation: "SQL_Latin1_General_CP1_CI_AS"},
			want: "CREATE DATABASE [SalesDW] COLLATE SQL_Latin1_General_CP1_CI_AS",
		},
		{
			name: "primary file only",
			opts: &CreateDatabaseRequest{
				PrimaryFile: &DatabaseFileSpec{
					Name: "SalesDW", Path: `F:\MSSQL\DATA\SalesDW.mdf`,
					SizeKB: 256 * 1024, GrowthKB: 64 * 1024,
				},
			},
			want: "CREATE DATABASE [SalesDW] ON PRIMARY \n" +
				"( NAME = [SalesDW], FILENAME = N'F:\\MSSQL\\DATA\\SalesDW.mdf', SIZE = 262144KB, FILEGROWTH = 65536KB )",
		},
		{
			name: "primary and log files, with collation",
			opts: &CreateDatabaseRequest{
				Collation: "SQL_Latin1_General_CP1_CI_AS",
				PrimaryFile: &DatabaseFileSpec{
					Name: "SalesDW", Path: `F:\MSSQL\DATA\SalesDW.mdf`,
					SizeKB: 256 * 1024, GrowthKB: 64 * 1024, MaxSizeKB: -1,
				},
				LogFile: &DatabaseFileSpec{
					Name: "SalesDW_log", Path: `L:\MSSQL\LOG\SalesDW_log.ldf`,
					SizeKB: 128 * 1024, GrowthPercent: 10,
				},
			},
			want: "CREATE DATABASE [SalesDW] ON PRIMARY \n" +
				"( NAME = [SalesDW], FILENAME = N'F:\\MSSQL\\DATA\\SalesDW.mdf', SIZE = 262144KB, MAXSIZE = UNLIMITED, FILEGROWTH = 65536KB ) \n" +
				"LOG ON \n" +
				"( NAME = [SalesDW_log], FILENAME = N'L:\\MSSQL\\LOG\\SalesDW_log.ldf', SIZE = 131072KB, FILEGROWTH = 10% ) " +
				"COLLATE SQL_Latin1_General_CP1_CI_AS",
		},
		{
			name: "Azure SQL Database",
			opts: &CreateDatabaseRequest{Collation: "Latin1_General_BIN2", Edition: "Stand'ard", ServiceObjective: "S0", MaxSizeGB: 250},
			want: "CREATE DATABASE [SalesDW] COLLATE Latin1_General_BIN2 (MAXSIZE = 250 GB, EDITION = 'Stand''ard', SERVICE_OBJECTIVE = 'S0')",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := buildCreateDatabaseStatement("SalesDW", c.opts)
			if got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// The service tier is syntax of Azure SQL Database only: elsewhere it is refused
// before the server sees it.
func TestCreateDatabaseServiceTier(t *testing.T) {
	azure := &Server{info: &ServerInfo{EngineEdition: EngineAzureSQLDatabase}}
	script, collector := WithScript(t.Context())
	if _, err := azure.CreateDatabase(script, CreateDatabaseRequest{Name: "d", ServiceObjective: "S0"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(collector.Statements(), ""); !strings.Contains(got, "(SERVICE_OBJECTIVE = 'S0')") {
		t.Errorf("scripted %q", got)
	}
	box := &Server{info: &ServerInfo{EngineEdition: EngineEnterprise}}
	for _, req := range []CreateDatabaseRequest{{Name: "d", Edition: "Basic"}, {Name: "d", ServiceObjective: "S0"}, {Name: "d", MaxSizeGB: 1}} {
		if _, err := box.CreateDatabase(script, req); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%+v: %v", req, err)
		}
	}
	if _, err := azure.CreateDatabase(script, CreateDatabaseRequest{Name: "d", MaxSizeGB: -1}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a negative size: %v", err)
	}
}

// A log file on its own is a valid request — "the default data file, this
// log" — but SQL Server refuses LOG ON without an ON clause, so the default
// data file has to be named for it. Scripted, so no server is needed: the
// default path comes from the cached ServerInfo, not a read.
func TestCreateDatabaseWithOnlyALogFileNamesTheDefaultDataFile(t *testing.T) {
	for _, tc := range []struct {
		dataPath, wantFile string
	}{
		{`C:\Program Files\MSSQL\DATA\`, `C:\Program Files\MSSQL\DATA\Sales'DW.mdf`},
		{`/var/opt/mssql/data/`, `/var/opt/mssql/data/Sales'DW.mdf`},
		{`D:\SQLData`, `D:\SQLData\Sales'DW.mdf`},
		{`/data`, `/data/Sales'DW.mdf`},
	} {
		srv := &Server{info: &ServerInfo{DefaultDataPath: tc.dataPath}}
		ctx, col := WithScript(context.Background())
		opts := &CreateDatabaseRequest{Name: "Sales'DW", LogFile: &DatabaseFileSpec{
			Name: "Sales'DW_log", Path: `L:\Sales'DW_log.ldf`, SizeKB: 12000 * 1024,
		}}
		if _, err := srv.CreateDatabase(ctx, *opts); err != nil {
			t.Fatalf("%s: CreateDatabase: %v", tc.dataPath, err)
		}
		want := "CREATE DATABASE [Sales'DW] ON PRIMARY \n" +
			"( NAME = [Sales'DW], FILENAME = " + QuoteLiteral(tc.wantFile) + " ) \n" +
			"LOG ON \n( NAME = [Sales'DW_log], FILENAME = N'L:\\Sales''DW_log.ldf', SIZE = 12288000KB )"
		if len(col.Statements()) != 1 || col.Statements()[0] != want {
			t.Errorf("%s: statements =\n%q\nwant\n%q", tc.dataPath, col.Statements(), want)
		}
		if opts.PrimaryFile != nil {
			t.Errorf("%s: the caller's options were modified", tc.dataPath)
		}
	}

	srv := &Server{info: &ServerInfo{}}
	ctx, col := WithScript(context.Background())
	_, err := srv.CreateDatabase(ctx, CreateDatabaseRequest{Name: "x", LogFile: &DatabaseFileSpec{Name: "x_log", Path: "/l/x_log.ldf"}})
	if err == nil || len(col.Statements()) != 0 {
		t.Errorf("no default data path: err=%v statements=%q, want an error and nothing sent", err, col.Statements())
	}
}

// A file spec with no Path is placed in the default data/log directory:
// CREATE DATABASE requires FILENAME (Msg 1036) and refuses a bare file name
// (Msg 5105) rather than resolving it, so the path has to be spelled out —
// or, with no default directory known, the request refused before sending.
func TestCreateDatabasePlacesAFileWithNoPath(t *testing.T) {
	for _, tc := range []struct {
		dataDir, logDir, wantData, wantLog string
	}{
		{`C:\MSSQL\DATA\`, `L:\LOG`, `C:\MSSQL\DATA\Sales'DW.mdf`, `L:\LOG\Sales'DW_log.ldf`},
		{`/var/opt/mssql/data`, `/var/opt/mssql/log/`, `/var/opt/mssql/data/Sales'DW.mdf`, `/var/opt/mssql/log/Sales'DW_log.ldf`},
	} {
		srv := &Server{info: &ServerInfo{DefaultDataPath: tc.dataDir, DefaultLogPath: tc.logDir}}
		ctx, col := WithScript(context.Background())
		req := CreateDatabaseRequest{
			Name:        "Sales'DW",
			PrimaryFile: &DatabaseFileSpec{Name: "Sales'DW", SizeKB: 8192},
			LogFile:     &DatabaseFileSpec{Name: "Sales'DW_log"},
		}
		if _, err := srv.CreateDatabase(ctx, req); err != nil {
			t.Fatalf("%s: CreateDatabase: %v", tc.dataDir, err)
		}
		want := "CREATE DATABASE [Sales'DW] ON PRIMARY \n" +
			"( NAME = [Sales'DW], FILENAME = " + QuoteLiteral(tc.wantData) + ", SIZE = 8192KB ) \n" +
			"LOG ON \n( NAME = [Sales'DW_log], FILENAME = " + QuoteLiteral(tc.wantLog) + " )"
		if len(col.Statements()) != 1 || col.Statements()[0] != want {
			t.Errorf("%s: statements =\n%q\nwant\n%q", tc.dataDir, col.Statements(), want)
		}
		if req.PrimaryFile.Path != "" || req.LogFile.Path != "" {
			t.Errorf("%s: the caller's file specs were modified", tc.dataDir)
		}
	}

	// A path given is kept as it is, even with no default directory.
	srv := &Server{info: &ServerInfo{}}
	ctx, col := WithScript(context.Background())
	if _, err := srv.CreateDatabase(ctx, CreateDatabaseRequest{Name: "x",
		PrimaryFile: &DatabaseFileSpec{Name: "x", Path: "/d/x.mdf"}}); err != nil {
		t.Fatalf("explicit path, no default directory: %v", err)
	}
	if want := "CREATE DATABASE [x] ON PRIMARY \n( NAME = [x], FILENAME = N'/d/x.mdf' )"; len(col.Statements()) != 1 || col.Statements()[0] != want {
		t.Errorf("statements = %q, want %q", col.Statements(), want)
	}

	for _, req := range []CreateDatabaseRequest{
		{Name: "x", PrimaryFile: &DatabaseFileSpec{Name: "x"}},
		{Name: "x", PrimaryFile: &DatabaseFileSpec{Name: "x", Path: "/d/x.mdf"}, LogFile: &DatabaseFileSpec{Name: "x_log"}},
	} {
		srv := &Server{info: &ServerInfo{}}
		ctx, col := WithScript(context.Background())
		_, err := srv.CreateDatabase(ctx, req)
		if !errors.Is(err, ErrInvalidRequest) || len(col.Statements()) != 0 {
			t.Errorf("no default directory: err=%v statements=%q, want ErrInvalidRequest and nothing sent", err, col.Statements())
		}
	}
}

func TestPlatformFromVersionString(t *testing.T) {
	cases := []struct {
		version string
		want    string
	}{
		{"Microsoft SQL Server 2025 - 17.0.1125.2 (X64)\n\tEnterprise Developer Edition (64-bit) on Windows 10 Pro 10.0 <X64>", "Windows"},
		{"Microsoft SQL Server 2025 - 17.0.4065.4 (X64)\n\tEnterprise Developer Edition (64-bit) on Linux (Ubuntu 24.04.4 LTS) <X64>", "Linux"},
		// A Managed Instance's banner names no host OS at all, verified
		// live 2026-09-09 against t-qmi-01.
		{"Microsoft SQL Azure (RTM) - 12.0.2000.8 \n\tJul 31 2026 11:07:27 \n\tCopyright (C) 2026 Microsoft Corporation", "Azure"},
		{"", ""},
	}
	for _, c := range cases {
		if got := platformFromVersionString(c.version); got != c.want {
			t.Errorf("platformFromVersionString(%q) = %q, want %q", firstLine(c.version), got, c.want)
		}
	}
}

func firstLine(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return before
	}
	return s
}

// The Managed Instance KILL batch waits for every session it killed: the wait
// once checked only database_id, so a session killed for its database lock
// from another context was still rolling back when the DROP ran (Msg 3702).
func TestKillDatabaseSessionsBatchWaitsForEverySessionItKills(t *testing.T) {
	got := killDatabaseSessionsBatch("App'DB")
	if !strings.Contains(got, "DB_ID(N'App''DB')") {
		t.Errorf("batch does not resolve the quoted name:\n%s", got)
	}
	kill, wait, ok := strings.Cut(got, "EXEC (@kill);")
	if !ok {
		t.Fatalf("no EXEC (@kill) in the batch:\n%s", got)
	}
	for part, text := range map[string]string{"KILL selection": kill, "wait loop": wait} {
		if !strings.Contains(text, databaseSessionPredicate) {
			t.Errorf("%s does not use databaseSessionPredicate:\n%s", part, text)
		}
	}
	if !strings.Contains(databaseSessionPredicate, "dm_tran_locks") {
		t.Error("databaseSessionPredicate no longer covers sessions holding a database lock")
	}
}

func TestDSNHostRefusesBadEmbeddedPort(t *testing.T) {
	bad := []string{"host,99999", `host\i,70000`, "host,65536", "host,0", "host:0",
		"host,-5", "host:+1500", `host\i,-5`, "tcp:host,99999"}
	for _, server := range bad {
		if _, _, err := dsnHost(ConnectionOptions{Server: server}); err == nil {
			t.Errorf("dsnHost(%q): no error", server)
		}
	}
	good := map[string]string{
		"host,1": "host:1", `host\i,65535`: "host:65535", "host": "host",
		"[fe80::1]:1500": "[fe80::1]:1500", "fe80::1%eth0,1500": "[fe80::1%eth0]:1500",
	}
	for server, want := range good {
		got, _, err := dsnHost(ConnectionOptions{Server: server})
		if err != nil || got != want {
			t.Errorf("dsnHost(%q) = %q, %v; want %q", server, got, err, want)
		}
	}
}
