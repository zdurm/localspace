package contract

// MaxPort is the highest TCP port number.
const MaxPort = 65535

// ProxyConfig is the proxy part of the machine settings, as the settings page edits it.
type ProxyRoot struct {
	Workspace string `json:"workspace" yaml:"workspace"`
	Service   string `json:"service" yaml:"service"`
}

type ProxyConfig struct {
	Root *ProxyRoot `json:"root,omitempty"`

	Provider  string `json:"provider"`
	HTTPPort  int    `json:"httpPort"`
	HTTPSPort int    `json:"httpsPort"`
	// Address is domain (host names through the proxy) or ip (each service at its own host port, no proxy).
	Address string `json:"address"`
	// Domain is the suffix of host names in domain mode, such as lo.
	Domain string `json:"domain"`
	// Host is {service}.{workspace} or {workspace}.{service}.
	Host string `json:"host"`
	// HTTPS is the default scheme; a template's own https: overrides it for its workspaces.
	HTTPS bool `json:"https"`
	// IP is loopback or lan, for ip mode.
	IP      string `json:"ip"`
	DNSPort int    `json:"dnsPort"`
}

// DNSStatus says whether names under the domain reach this machine.
type DNSStatus struct {
	// Needed is false for the domain localhost and for ip mode.
	Needed bool   `json:"needed"`
	Domain string `json:"domain"`
	// Running says the DNS container runs.
	Running bool `json:"running"`
	// Resolver says the operating system sends the domain's queries to it.
	Resolver bool `json:"resolver"`
	// Setup is the one-time command that sets the resolver up, `lo proxy dns setup`; empty when not needed or done.
	Setup string `json:"setup"`
	// Runs is what Setup runs with sudo to write the resolver file, shown so nobody types their password blind.
	Runs  string `json:"runs,omitempty"`
	LANIP string `json:"lanIp,omitempty"`
}

// Settings is what the settings page shows.
type Settings struct {
	Proxy   ProxyConfig `json:"proxy"`
	DNS     DNSStatus   `json:"dns"`
	Example string      `json:"example"`
	// CA is the proxy's local certificate authority, which HTTPS URLs are signed by; nil until the proxy has made it.
	CA *CAStatus `json:"ca,omitempty"`
	// Restart lists workspaces with a running service whose public URL a restart would change: it still runs with
	// the one it started with.
	Restart []string `json:"restart,omitempty"`
	// Usage is whether localspace records what workspaces use.
	Usage UsageConfig `json:"usage"`
}

// CAStatus says whether this machine trusts the proxy's local CA, so browsers accept its HTTPS certificates.
type CAStatus struct {
	// Path is the CA certificate, exported from the proxy.
	Path    string `json:"path"`
	Trusted bool   `json:"trusted"`
	// Needed is false while no public URL is HTTPS: in ip mode, or when HTTPS is off by default and no workspace's
	// template turns it on. The one-time setup asks to trust the CA only when it is needed.
	Needed bool `json:"needed"`
	// Setup is the one-time command that trusts it, `lo proxy trust`; empty once trusted.
	Setup string `json:"setup"`
	// Runs is what Setup runs with sudo, shown so nobody types their password blind.
	Runs string `json:"runs,omitempty"`
}
