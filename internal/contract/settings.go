package contract

import (
	"fmt"
	"strings"
)

// MaxPort is the highest TCP port number.
const MaxPort = 65535

// ProxyRoot selects the exposed service that also answers at the global domain.
type ProxyRoot struct {
	Workspace string `json:"workspace" yaml:"workspace"`
	Service   string `json:"service" yaml:"service"`
}

// ProxyConfig is the proxy part of the machine settings, as the settings page edits it.
type ProxyConfig struct {
	Root      *ProxyRoot `json:"root,omitempty"`
	Provider  string     `json:"provider"`
	HTTPPort  int        `json:"httpPort"`
	HTTPSPort int        `json:"httpsPort"`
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

// DNSStatus says whether names under the domains reach this machine.
type DNSStatus struct {
	// Needed is false when no domain needs the DNS server: the domain is localhost, no domain is added, or ip mode
	// uses no names.
	Needed bool `json:"needed"`
	// Domain is the proxy's domain, whose every name is this machine.
	Domain string `json:"domain"`
	// Port is where the DNS server listens on 127.0.0.1, or will.
	Port int `json:"port"`
	// Running says the DNS container runs.
	Running bool `json:"running"`
	// Resolver says the operating system sends every domain's queries to it.
	Resolver bool `json:"resolver"`
	// Setup is the one-time command that sets the resolvers up, `lo proxy dns setup`; empty when not needed or done.
	Setup string `json:"setup"`
	// Runs is what Setup runs with sudo to write the missing resolver files, shown so nobody types their password
	// blind.
	Runs  string `json:"runs,omitempty"`
	LANIP string `json:"lanIp,omitempty"`
	// Domains are the proxy's domain first, when it needs the DNS server, then each domain added to the settings.
	Domains []DNSDomain `json:"domains"`
	// Notes warn about settings that work but surprise: a registrable domain, a domain browsers force HTTPS for.
	Notes []string `json:"notes,omitempty"`
}

// DNSDomain is one domain the DNS server answers.
type DNSDomain struct {
	Name string `json:"name"`
	// Default is the proxy's domain: every name under it is this machine. Another domain answers only Names.
	Default bool `json:"default,omitempty"`
	// Template is the template that asked for the domain; empty for the proxy's and for one added by hand.
	Template string `json:"template,omitempty"`
	// Names are the host names workspaces use under the domain now, and the DNS server answers.
	Names []string `json:"names"`
	// Resolver says the operating system sends the domain's queries to the DNS server.
	Resolver bool `json:"resolver"`
	// Remove is what `lo proxy dns rm` runs with sudo to delete the resolver file; empty when there is none.
	Remove string `json:"remove,omitempty"`
}

// DomainsError is the refusal to use a template whose domains this machine has not approved: [NewRequest].AllowDomains
// and [UpRequest].AllowDomains approve them. Only the person who owns the machine approves, as a template comes from a
// repository and must not change name resolution on its own.
type DomainsError struct {
	Template string   `json:"template"`
	Domains  []string `json:"domains"`
}

func (e *DomainsError) Error() string {
	list := strings.Join(e.Domains, " and ")
	it := "it"

	if len(e.Domains) > 1 {
		it = "them"
	}

	return fmt.Sprintf(
		"template %s wants localspace to answer %s on this machine; add %s with --yes, or lo proxy dns add %s",
		e.Template,
		list,
		it,
		strings.Join(e.Domains, " "),
	)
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
	// PortNotes say why the proxy listens on other ports than the settings name, such as another program holding
	// 443, or the port being free now for `lo proxy restart` to take.
	PortNotes []string `json:"portNotes,omitempty"`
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
