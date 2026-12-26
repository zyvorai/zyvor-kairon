// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/loglevel"
	"github.com/zyvorai/kairon/internal/metrics"
	"github.com/zyvorai/kairon/internal/ratelimit"
	"github.com/zyvorai/kairon/internal/scheduler"
	"github.com/zyvorai/kairon/internal/uiapi"
)

var version = "dev"

// sharedStateSyncInterval bounds how often this replica polls the shared
// ConfigMap and the Users-backing Secret for state a different replica
// wrote -- see uiapi.Server.RunSharedStateSync's own doc comment. Same
// shape as kairon-node/kairon-controller's own tlsReloadInterval consts:
// the interval lives with the caller, not the reusable package.
const sharedStateSyncInterval = 15 * time.Second

func main() {
	os.Exit(run())
}

// run returns the process exit code rather than calling os.Exit directly,
// so every deferred cleanup (e.g. cancel()) actually runs before exit.
func run() int {
	if len(os.Args) >= 2 && os.Args[1] == "-hash-password" {
		return hashPassword(os.Args[2:])
	}
	atlasURL := flag.String("atlas-url", os.Getenv("KAIRON_UI_ATLAS_URL"), "Zyvor Atlas storage gateway base URL (e.g. http://atlas.atlas-system:5110); enables the read-only Storage views. Empty disables them")
	atlasTokenFile := flag.String("atlas-token-file", os.Getenv("KAIRON_UI_ATLAS_TOKEN_FILE"), "file holding the Atlas bearer token (falls back to KAIRON_UI_ATLAS_TOKEN)")
	atlasConsoleURL := flag.String("atlas-console-url", os.Getenv("KAIRON_UI_ATLAS_CONSOLE_URL"), "optional browser URL of the Atlas console, shown as an \"Open in Atlas\" link")
	listenAddr := flag.String("listen", env("KAIRON_UI_LISTEN", ":18082"), "listen address (serves both /api/v1/... and the built web UI); HTTPS unless -insecure-http is set")
	tlsCert := flag.String("tls-cert", env("KAIRON_UI_TLS_CERT", ""), "serve HTTPS with this PEM certificate (needs -tls-key); empty generates a self-signed certificate at startup, which changes on every restart")
	tlsKey := flag.String("tls-key", env("KAIRON_UI_TLS_KEY", ""), "PEM private key for -tls-cert; both are reloaded when the files change")
	insecureHTTP := flag.Bool("insecure-http", os.Getenv("KAIRON_UI_INSECURE_HTTP") == "true", "serve plain HTTP instead of HTTPS. Logins and bearer tokens then cross the network in clear text; only for a trusted loopback or a dev setup. Also KAIRON_UI_INSECURE_HTTP=true")
	webDir := flag.String("web-dir", env("KAIRON_UI_WEB_DIR", ""), "directory containing the built web/dist SPA; empty serves API-only")
	token := flag.String("token", "", "static bearer token required on every /api/v1/... request; when unset, $KAIRON_UI_TOKEN is used (its value is never shown as a default)")
	allowUnauthenticated := flag.Bool("allow-unauthenticated", env("KAIRON_UI_ALLOW_UNAUTHENTICATED", "false") == "true", "start without a token -- local development only, refused by default")
	rateLimitRPS := flag.Float64("rate-limit-rps", 20, "requests per second allowed per remote address across every route, sustained (0 disables rate limiting entirely) -- distinct from and in addition to the per-username login lockout, which only throttles repeated failed passwords")
	rateLimitBurst := flag.Int("rate-limit-burst", 40, "requests a remote address may burst above -rate-limit-rps before throttling kicks in")
	trustedProxyHeader := flag.String("trusted-proxy-header", env("KAIRON_UI_TRUSTED_PROXY_HEADER", ""), "header (e.g. X-Forwarded-For) to read the real client address from for rate limiting, instead of the immediate TCP peer -- only trusted from a peer matching -trusted-proxy-cidrs; empty (the default) is unchanged behavior")
	trustedProxyCIDRs := flag.String("trusted-proxy-cidrs", env("KAIRON_UI_TRUSTED_PROXY_CIDRS", ""), "comma-separated CIDRs (e.g. your Ingress/load-balancer's pod or node network) that -trusted-proxy-header is ever trusted from; required alongside it, otherwise any direct client could spoof that header")
	namespaceScopingEnabled := flag.Bool("namespace-scoping-enabled", env("KAIRON_UI_NAMESPACE_SCOPING_ENABLED", "false") == "true", "restrict each non-admin session-token operator to the namespaces listed in their own ui.auth.users[].namespaces entry or reachable via ui.oidc.namespaceGroups; false (the default) is today's unchanged behavior -- every authenticated operator sees and acts on every namespace")
	imageStoreDir := flag.String("image-store-dir", env("KAIRON_UI_IMAGE_STORE_DIR", ""), "directory for images uploaded with kaironctl image upload; empty disables the image store")
	imageStorePublicURL := flag.String("image-store-public-url", env("KAIRON_UI_IMAGE_STORE_PUBLIC_URL", ""), "base URL kairon-node downloads uploaded images from (e.g. http://kairon-ui.kairon-system.svc:18082); empty uses the upload request's host")
	imageStoreMaxBytes := flag.Int64("image-store-max-bytes", envInt64("KAIRON_UI_IMAGE_STORE_MAX_BYTES", 64<<30), "largest accepted upload in bytes (0 = unlimited)")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	// Not the flag's default: --help would print it.
	if *token == "" {
		*token = os.Getenv("KAIRON_UI_TOKEN")
	}
	if *showVersion {
		fmt.Println(version)
		return 0
	}

	logLevel := new(slog.LevelVar)
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	atlasToken := envTrim("KAIRON_UI_ATLAS_TOKEN")
	if *atlasTokenFile != "" {
		b, err := os.ReadFile(*atlasTokenFile)
		if err != nil {
			log.Error("read -atlas-token-file", "error", err)
			os.Exit(1)
		}
		atlasToken = strings.TrimSpace(string(b))
	}

	users, err := loadUsers(os.Getenv("KAIRON_UI_USERS_JSON"), os.Getenv("KAIRON_UI_DEFAULT_ADMIN_PASSWORD"))
	if err != nil {
		log.Error("loading users", "error", err)
		return 1
	}

	// OIDC/SSO config is all-or-nothing: issuer, client ID, and redirect
	// URL together, or none at all -- same "fail closed on a half-set
	// group of flags" posture as -migration-data-tls's own three flags.
	// kairon-ui can't safely guess its own externally-reachable HTTPS URL
	// (proxies, ingress hostnames vary), so the redirect URL is always
	// explicit, never inferred from the incoming request.
	oidcIssuerURL := os.Getenv("KAIRON_UI_OIDC_ISSUER_URL")
	oidcClientID := os.Getenv("KAIRON_UI_OIDC_CLIENT_ID")
	oidcRedirectURL := os.Getenv("KAIRON_UI_OIDC_REDIRECT_URL")
	oidcConfigured := oidcIssuerURL != "" || oidcClientID != "" || oidcRedirectURL != ""
	if oidcConfigured && (oidcIssuerURL == "" || oidcClientID == "" || oidcRedirectURL == "") {
		log.Error("secure startup refused", "reason", "OIDC/SSO requires $KAIRON_UI_OIDC_ISSUER_URL, $KAIRON_UI_OIDC_CLIENT_ID, and $KAIRON_UI_OIDC_REDIRECT_URL together")
		return 1
	}

	if (len(users) > 0 || oidcConfigured) && os.Getenv("KAIRON_UI_SESSION_SECRET") == "" {
		log.Error("secure startup refused", "reason", "$KAIRON_UI_SESSION_SECRET is required whenever username/password login or OIDC/SSO is configured")
		return 1
	}

	// Secure startup refusal, same posture as every other kairon
	// component's fail-closed validation (e.g. -migration-data-tls
	// requiring all three cert flags together): kairon-ui is a
	// human-facing dashboard capable of creating/deleting Machines and
	// forcing migration recovery actions, so it must not silently come up
	// wide open just because an operator forgot to set a token, a user,
	// or OIDC/SSO.
	if *token == "" && len(users) == 0 && !oidcConfigured && !*allowUnauthenticated {
		log.Error("secure startup refused", "reason", "-token (or $KAIRON_UI_TOKEN), $KAIRON_UI_USERS_JSON/$KAIRON_UI_DEFAULT_ADMIN_PASSWORD, or OIDC/SSO is required unless -allow-unauthenticated is set")
		return 1
	}
	if *token == "" && len(users) == 0 && !oidcConfigured {
		log.Warn("unauthenticated mode enabled -- every /api/v1/... route is open to anyone who can reach this server")
	}

	if env("KAIRON_UI_RBAC_ACTIONS", "false") == "true" && (*token != "" || (len(users) == 0 && !oidcConfigured)) {
		log.Warn("KAIRON_UI_RBAC_ACTIONS is on: the shared token and unauthenticated callers have no Kubernetes identity and are refused on guest and write routes")
	}

	kc, err := kube.FromEnvironment()
	if err != nil {
		log.Error("kubernetes client", "error", err)
		return 1
	}
	rec := metrics.NewUIRecorder()
	kc.Observe = rec.ObserveAPIRequest

	consoleTLS, err := consoleTLSConfig(os.Getenv("KAIRON_NODE_CONSOLE_CA"), os.Getenv("KAIRON_NODE_CONSOLE_SERVER_NAME"))
	if err != nil {
		log.Error("console TLS", "error", err)
		return 1
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	go loglevel.Watch(ctx, kc, loglevel.Namespace(), "ui", "", logLevel, log)

	var rateLimiter *ratelimit.Limiter
	if *rateLimitRPS > 0 {
		rateLimiter = ratelimit.New(*rateLimitRPS, *rateLimitBurst)
		go rateLimiter.Run(ctx, 5*time.Minute, 30*time.Minute)
	}

	// -trusted-proxy-header/-trusted-proxy-cidrs are all-or-nothing, same
	// "fail closed on a half-set group of flags" posture OIDC's three
	// flags already use above -- a header configured with no trusted
	// CIDRs (or vice versa) is silently never applied by uiapi.Server
	// itself (see clientIP), so refusing startup here surfaces the
	// misconfiguration immediately instead of an operator wondering why
	// rate limiting still collapses behind their load balancer.
	trustedProxyConfigured := *trustedProxyHeader != "" || *trustedProxyCIDRs != ""
	if trustedProxyConfigured && (*trustedProxyHeader == "" || *trustedProxyCIDRs == "") {
		log.Error("secure startup refused", "reason", "-trusted-proxy-header and -trusted-proxy-cidrs must both be set together, or neither")
		return 1
	}
	var trustedProxyNets []*net.IPNet
	for _, cidr := range splitNonEmpty(*trustedProxyCIDRs, ",") {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			log.Error("secure startup refused", "reason", "invalid -trusted-proxy-cidrs entry", "cidr", cidr, "error", err)
			return 1
		}
		trustedProxyNets = append(trustedProxyNets, ipNet)
	}

	namespaceGroups, err := loadNamespaceGroups(os.Getenv("KAIRON_UI_OIDC_NAMESPACE_GROUPS"))
	if err != nil {
		log.Error("parsing $KAIRON_UI_OIDC_NAMESPACE_GROUPS", "error", err)
		return 1
	}

	var oidcAuth *uiapi.OIDCAuth
	if oidcConfigured {
		discoverCtx, discoverCancel := context.WithTimeout(ctx, 15*time.Second)
		oidcAuth, err = newOIDCAuth(discoverCtx, oidcIssuerURL, oidcClientID, envTrim("KAIRON_UI_OIDC_CLIENT_SECRET"), oidcRedirectURL,
			env("KAIRON_UI_OIDC_USERNAME_CLAIM", "email"), env("KAIRON_UI_OIDC_GROUPS_CLAIM", "groups"),
			strings.Split(env("KAIRON_UI_OIDC_SCOPES", "openid,profile,email"), ","), splitNonEmpty(env("KAIRON_UI_OIDC_ADMIN_GROUPS", ""), ","), namespaceGroups,
			env("KAIRON_UI_OIDC_IDP_LOGOUT", "false") == "true", env("KAIRON_UI_OIDC_POST_LOGOUT_REDIRECT_URL", ""))
		discoverCancel()
		if err != nil {
			log.Error("OIDC/SSO setup failed", "error", err)
			return 1
		}
		log.Info("OIDC/SSO configured", "issuer", oidcIssuerURL, "clientID", oidcClientID, "providerLogout", oidcAuth.IDPLogout && oidcAuth.EndSessionEndpoint != "")
		if oidcAuth.IDPLogout && oidcAuth.EndSessionEndpoint == "" {
			log.Warn("KAIRON_UI_OIDC_IDP_LOGOUT is true but the provider's discovery document has no end_session_endpoint; sign-out stays local to Kairon")
		}
	}

	if err := scheduler.SetMachineMemoryOverhead(env("KAIRON_MACHINE_MEMORY_OVERHEAD", "256Mi")); err != nil {
		log.Error("startup refused", "reason", err.Error())
		return 1
	}
	srv := &uiapi.Server{
		KaironNamespace: os.Getenv("KAIRON_UI_NAMESPACE"),
		Kube:            kc,
		Log:             log,
		Token:           *token,
		WebDir:          *webDir,
		Users:           users,
		SessionSecret:   []byte(os.Getenv("KAIRON_UI_SESSION_SECRET")),
		LoginHint:       loginHint(),
		DefaultPassword: wellKnownPassword(),
		AtlasURL:        *atlasURL,
		AtlasToken:      atlasToken,
		AtlasConsoleURL: *atlasConsoleURL,
		Version:         version,
		// UsersSecretName empty (the default) means POST
		// /api/v1/auth/password and POST /api/v1/users/{username}/password
		// are refused -- set only when the Helm chart owns the
		// kairon-ui-users Secret it seeded Users from (see
		// charts/kairon/templates/all.yaml); a bare-metal deploy
		// (scripts/deploy-remote.sh) has no Kubernetes Secret to write
		// back to and leaves these unset, which is the correct fallback,
		// not a bug.
		UsersSecretNamespace: os.Getenv("KAIRON_UI_NAMESPACE"),
		UsersSecretName:      os.Getenv("KAIRON_UI_USERS_SECRET_NAME"),
		UsersSecretKey:       env("KAIRON_UI_USERS_SECRET_KEY", "users.json"),
		// SharedStateConfigMapName empty (the default) means every
		// mutation below stays purely in this process's own memory --
		// correct for a single replica. Set only once ui.replicaCount > 1
		// (see the Helm chart), so session revocation, login lockout, and
		// console tickets stay correct across replicas too -- see
		// docs/guides/kairon-ui-ha.md.
		SharedStateNamespace:     os.Getenv("KAIRON_UI_NAMESPACE"),
		SharedStateConfigMapName: os.Getenv("KAIRON_UI_SHARED_STATE_CONFIGMAP_NAME"),
		OIDC:                     oidcAuth,
		// ConsoleToken/ConsolePort must match the value every kairon-node
		// is configured with (KAIRON_NODE_CONSOLE_TOKEN/-console-addr);
		// either empty disables the VNC console feature (see console.go).
		ConsoleToken: envTrim("KAIRON_NODE_CONSOLE_TOKEN"),
		ConsolePort:  env("KAIRON_NODE_CONSOLE_PORT", "8090"),
		ConsoleTLS:   consoleTLS,
		// RBACConsoleCheck false (the default) is unchanged, annotation-
		// only console authorization -- see uiapi.Server's own doc comment.
		RBACConsoleCheck:        env("KAIRON_UI_RBAC_CONSOLE_CHECK", "false") == "true",
		RBACActions:             env("KAIRON_UI_RBAC_ACTIONS", "false") == "true",
		RBACOIDCUserPrefix:      rbacPrefix("KAIRON_UI_RBAC_OIDC_USER_PREFIX"),
		RBACOIDCGroupPrefix:     rbacPrefix("KAIRON_UI_RBAC_OIDC_GROUP_PREFIX"),
		SandboxOperatorExec:     env("KAIRON_UI_SANDBOX_OPERATOR_EXEC", "false") == "true",
		AgentSessionPreviews:    env("KAIRON_UI_AGENT_SESSION_PREVIEWS", "false") == "true",
		Metrics:                 rec,
		RateLimit:               rateLimiter,
		TrustedProxyHeader:      *trustedProxyHeader,
		TrustedProxyCIDRs:       trustedProxyNets,
		NamespaceScopingEnabled: *namespaceScopingEnabled,
		ImageStoreDir:           *imageStoreDir,
		ImageStorePublicURL:     *imageStorePublicURL,
		ImageStoreMaxBytes:      *imageStoreMaxBytes,
	}
	mode, err := resolveTransport(*tlsCert, *tlsKey, *insecureHTTP)
	if err != nil {
		log.Error("invalid flags", "error", err)
		return 2
	}
	httpServer := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	switch mode {
	case modeCertFiles:
		tlsCfg, watcher, err := newServerTLS(log, *tlsCert, *tlsKey)
		if err != nil {
			log.Error("tls", "error", err)
			return 1
		}
		httpServer.TLSConfig = tlsCfg
		go watcher.Run(ctx, 30*time.Second)
		if leaf, err := leafFromFile(*tlsCert); err == nil {
			srv.TLSSelfSigned = isSelfSigned(leaf)
		}
	case modeEphemeral:
		tlsCfg, leaf, err := newEphemeralTLS(os.Getenv("KAIRON_UI_TLS_SANS"))
		if err != nil {
			log.Error("generate a self-signed certificate", "error", err)
			return 1
		}
		httpServer.TLSConfig = tlsCfg
		srv.TLSSelfSigned = isSelfSigned(leaf)
		log.Warn("serving HTTPS with a self-signed certificate generated at startup: browsers will warn and it changes on every restart; set -tls-cert/-tls-key (or KAIRON_UI_TLS_CERT/KEY, Helm ui.tls.secretName) for a stable one")
	case modeHTTP:
		log.Warn("serving plain HTTP (-insecure-http): logins and bearer tokens cross the network in clear text; use only on a trusted loopback or in development")
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer shutdownCancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	go srv.RunSharedStateSync(ctx, sharedStateSyncInterval)
	go srv.RunMetricsSampler(ctx, 15*time.Second)

	log.Info("kairon-ui listening", "address", *listenAddr, "scheme", mode.scheme(), "webDir", *webDir, "authenticated", *token != "" || len(users) > 0, "loginUsers", len(users))
	var serveErr error
	if mode == modeHTTP {
		serveErr = httpServer.ListenAndServe()
	} else {
		// The certificate comes from httpServer.TLSConfig.
		serveErr = httpServer.ListenAndServeTLS("", "")
	}
	if serveErr != nil && serveErr != http.ErrServerClosed {
		log.Error("http server", "error", serveErr)
		return 1
	}
	return 0
}

// consoleTLSConfig builds the TLS config kairon-ui uses to verify a
// kairon-node's console-relay server certificate, from a CA PEM file path
// ($KAIRON_NODE_CONSOLE_CA). Empty caPath means every kairon-node's
// console listener is plaintext (ws://), which the chart and
// deploy-remote.sh only do when TLS is switched off by name. One-way TLS
// only: the shared KAIRON_NODE_CONSOLE_TOKEN already
// authenticates kairon-ui to kairon-node, so no client certificate is
// needed here.
func consoleTLSConfig(caPath, serverName string) (*tls.Config, error) {
	if caPath == "" {
		return nil, nil
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("read console CA %s: %w", caPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("console CA %s contains no certificates", caPath)
	}
	// serverName, when set, is the name the node certificate is verified
	// against instead of the address being dialled. A fixed name lets one
	// certificate (the chart's generated one) serve every node, whatever its
	// IP, the same way migration.tlsServerName does. Empty verifies against
	// the dialled host, which needs the node's address in the certificate.
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool, ServerName: serverName}, nil
}

// newOIDCAuth resolves an OIDC provider's discovery document
// (/.well-known/openid-configuration) and builds the uiapi.OIDCAuth
// oidc.go's handlers use for the rest of the process's life. A network
// call, deliberately made once at startup rather than lazily on first
// login -- a misconfigured issuer fails the container immediately (a
// visible CrashLoopBackOff), not a confusing 500 the first time an
// operator actually tries to sign in.
func newOIDCAuth(ctx context.Context, issuerURL, clientID, clientSecret, redirectURL, usernameClaim, groupsClaim string, scopes, adminGroups []string, namespaceGroups map[string][]string, idpLogout bool, postLogoutRedirectURL string) (*uiapi.OIDCAuth, error) {
	provider, err := oidc.NewProvider(ctx, issuerURL)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery against %s: %w", issuerURL, err)
	}
	var discovered struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	if err := provider.Claims(&discovered); err != nil {
		return nil, fmt.Errorf("reading the OIDC discovery document of %s: %w", issuerURL, err)
	}
	if postLogoutRedirectURL == "" {
		// The callback is the one URI every provider preset registers, so it
		// is the default; the callback handler sends such a return to "/".
		postLogoutRedirectURL = redirectURL
	}
	if u, perr := url.Parse(postLogoutRedirectURL); perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("$KAIRON_UI_OIDC_POST_LOGOUT_REDIRECT_URL must be an absolute http(s) URL")
	}
	return &uiapi.OIDCAuth{
		IDPLogout:             idpLogout,
		EndSessionEndpoint:    discovered.EndSessionEndpoint,
		PostLogoutRedirectURL: postLogoutRedirectURL,
		OAuth2: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  redirectURL,
			Scopes:       scopes,
		},
		// ClientSecret above may legitimately be empty -- a public client
		// relying on PKCE alone (oidc.go's handleOIDCLogin always sends a
		// PKCE challenge) is a normal, common OIDC pattern, not a
		// misconfiguration this needs to refuse.
		Verifier:      provider.Verifier(&oidc.Config{ClientID: clientID}),
		UsernameClaim: usernameClaim,
		// GroupsClaim/AdminGroups both empty (the default) means every
		// OIDC session stays a normal, non-admin operator identity
		// regardless of what groups the IdP reports -- exactly Kairon's
		// behavior before these existed. See uiapi.Server.isAdminIdentity.
		GroupsClaim: groupsClaim,
		AdminGroups: adminGroups,
		// NamespaceGroups empty (the default) means an OIDC session
		// contributes no namespaces of its own when
		// ui.auth.namespaceScoping.enabled is on -- see
		// uiapi.Server.authorizedForNamespace and loadNamespaceGroups
		// below.
		NamespaceGroups: namespaceGroups,
	}, nil
}

// namespaceGroupEntry is $KAIRON_UI_OIDC_NAMESPACE_GROUPS's own wire
// shape -- a JSON array (not a map) because it mirrors
// ui.oidc.namespaceGroups' own Helm values shape exactly
// (charts/kairon/values.yaml), which is itself a list of {group,
// namespaces} entries rather than a map, for the same reason
// ui.auth.users is a list rather than a map keyed by username: Helm
// values.yaml lists are easier to append to/override piecemeal than map
// keys are.
type namespaceGroupEntry struct {
	Group      string   `json:"group"`
	Namespaces []string `json:"namespaces"`
}

// loadNamespaceGroups parses $KAIRON_UI_OIDC_NAMESPACE_GROUPS (a JSON
// array of namespaceGroupEntry) into the map[string][]string shape
// uiapi.OIDCAuth.NamespaceGroups actually uses at request time. Empty
// input (the default -- ui.oidc.namespaceGroups unset) returns a nil map,
// same as every other namespace-scoping field defaulting to "off."
func loadNamespaceGroups(raw string) (map[string][]string, error) {
	if raw == "" {
		return nil, nil
	}
	var entries []namespaceGroupEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("parse $KAIRON_UI_OIDC_NAMESPACE_GROUPS: %w", err)
	}
	out := make(map[string][]string, len(entries))
	for _, e := range entries {
		out[e.Group] = append(out[e.Group], e.Namespaces...)
	}
	return out, nil
}

// envTrim returns $k with surrounding whitespace removed. Credentials that
// come from a Kubernetes Secret created with `--from-file` carry the file's
// trailing newline; sent verbatim, an OIDC client secret makes the identity
// provider answer invalid_client and a bearer token is an invalid HTTP header
// value. Only use it for values that can never legitimately start or end with
// whitespace (not for $KAIRON_UI_SESSION_SECRET, an HMAC key whose bytes
// matter).
func envTrim(k string) string {
	return strings.TrimSpace(os.Getenv(k))
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt64(k string, d int64) int64 {
	if v, err := strconv.ParseInt(os.Getenv(k), 10, 64); err == nil {
		return v
	}
	return d
}

// splitNonEmpty splits a comma-separated list and trims/drops empty
// entries -- unlike a bare strings.Split, an empty input produces an
// empty (nil) slice rather than []string{""}, so
// $KAIRON_UI_OIDC_ADMIN_GROUPS unset means len(AdminGroups) == 0
// (OIDC-derived admin disabled entirely), not a slice holding one
// spurious empty-string "group".
func splitNonEmpty(s, sep string) []string {
	var out []string
	for _, part := range strings.Split(s, sep) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// loadUsers builds the operator account list from $KAIRON_UI_USERS_JSON
// (pre-hashed accounts an operator configured directly) plus, if set, one
// additional account bcrypt-hashed right here from
// $KAIRON_UI_DEFAULT_ADMIN_PASSWORD -- the Helm-generated default admin
// password (see charts/kairon/templates/all.yaml). This is the only place
// a plaintext password ever exists in this process; every
// operator-configured account arrives already hashed.
func loadUsers(usersJSON, defaultAdminPassword string) ([]uiapi.User, error) {
	var users []uiapi.User
	if usersJSON != "" {
		if err := json.Unmarshal([]byte(usersJSON), &users); err != nil {
			return nil, fmt.Errorf("parse $KAIRON_UI_USERS_JSON: %w", err)
		}
		for _, u := range users {
			if strings.HasPrefix(u.Username, uiapi.OIDCSubjectPrefix) {
				return nil, fmt.Errorf("$KAIRON_UI_USERS_JSON: username %q uses the reserved %q prefix (it namespaces OIDC sessions)", u.Username, uiapi.OIDCSubjectPrefix)
			}
		}
	}
	if defaultAdminPassword != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(defaultAdminPassword), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("hash default admin password: %w", err)
		}
		users = append(users, uiapi.User{Username: "admin", PasswordHash: string(hash), IsAdmin: true})
	}
	return users, nil
}

// hashPassword implements `kairon-ui -hash-password PASSWORD|-`: prints a
// bcrypt hash suitable for ui.auth.users' passwordHash field and exits,
// without starting the server. "-" reads the password from the first line of
// stdin, which keeps it out of shell history and the process list.
func hashPassword(args []string) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(os.Stderr, "usage: kairon-ui -hash-password PASSWORD|-  (- reads it from stdin)")
		return 2
	}
	password := args[0]
	if password == "-" {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if password = strings.TrimRight(line, "\r\n"); password == "" {
			fmt.Fprintln(os.Stderr, "error: no password on stdin")
			return 2
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	fmt.Println(string(hash))
	return 0
}

const wellKnownDefaultPassword = "Admin@321"

// wellKnownPassword returns the opt-in well-known lab password while it is
// the configured admin password, so logins using it can be flagged.
func wellKnownPassword() string {
	if os.Getenv("KAIRON_UI_DEFAULT_ADMIN_PASSWORD") == wellKnownDefaultPassword {
		return wellKnownDefaultPassword
	}
	return ""
}

// loginHint is the text shown under the dashboard sign-in form. An explicit
// KAIRON_UI_LOGIN_HINT wins; otherwise the well-known lab default is
// advertised only while the admin password is still that exact value.
func loginHint() string {
	if h := strings.TrimSpace(os.Getenv("KAIRON_UI_LOGIN_HINT")); h != "" {
		return h
	}
	if os.Getenv("KAIRON_UI_DEFAULT_ADMIN_PASSWORD") == "Admin@321" {
		return "Lab default login: admin / Admin@321 \u2014 change it before exposing this dashboard."
	}
	return ""
}

// rbacPrefix reads a Kubernetes name prefix for OIDC identities. Unset means
// "oidc:", which cannot collide with an existing cluster user; "-" means no
// prefix, like kube-apiserver's --oidc-username-prefix.
func rbacPrefix(key string) string {
	switch v := env(key, "oidc:"); v {
	case "-":
		return ""
	default:
		return v
	}
}
