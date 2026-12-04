package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gofrs/flock"
	"go.yaml.in/yaml/v3"

	"github.com/sanlilab/localspace/internal/contract"
)

// ProxySettings choose the proxy that serves public URLs, how those URLs are named and where they point.
type ProxySettings struct {
	Root *contract.ProxyRoot `yaml:"root,omitempty"`

	Provider  string `yaml:"provider"`
	HTTPPort  int    `yaml:"http_port"`
	HTTPSPort int    `yaml:"https_port"`
	// Address is how public URLs reach a service: by host name through the proxy (domain), or at its own host port
	// without the proxy (ip).
	Address string `yaml:"address"`
	// Domain is the suffix of the host names in domain mode.
	Domain string `yaml:"domain"`
	// Host orders the service and the workspace in a host name: [HostServiceFirst] or [HostWorkspaceFirst].
	Host string `yaml:"host"`
	// HTTPS is the default scheme of public URLs, true unless the file says false; a template's https: overrides it
	// for its own workspaces.
	HTTPS bool `yaml:"https"`
	// IP is the address of ip mode: loopback or lan.
	IP string `yaml:"ip"`
	// DNSPort is where the DNS server answering the domain listens on 127.0.0.1.
	DNSPort int `yaml:"dns_port"`
}

// Proxy settings and their defaults.
const (
	DefaultProxy     = "caddy"
	DefaultHTTPPort  = 7080
	DefaultHTTPSPort = 7443
	DefaultDomain    = "lo"
	DefaultDNSPort   = 7053
	// DefaultHTTPS makes public URLs HTTPS: a domain other than localhost is a secure context only over HTTPS, so
	// service workers, crypto.subtle and Secure cookies work only then.
	DefaultHTTPS = true

	AddressDomain = "domain"
	AddressIP     = "ip"

	HostServiceFirst   = "{service}.{workspace}"
	HostWorkspaceFirst = "{workspace}.{service}"

	IPLoopback = "loopback"
	IPLAN      = "lan"

	// DomainLocalhost needs no DNS server: browsers and operating systems resolve it themselves (RFC 6761).
	DomainLocalhost = "localhost"
)

// WithDefaults fills every empty setting with its default.
func (p ProxySettings) WithDefaults() ProxySettings {
	fill := func(v *string, def string) {
		if *v == "" {
			*v = def
		}
	}

	fillPort := func(v *int, def int) {
		if *v == 0 {
			*v = def
		}
	}

	fill(&p.Provider, DefaultProxy)
	fill(&p.Address, AddressDomain)
	fill(&p.Domain, DefaultDomain)
	fill(&p.Host, HostServiceFirst)
	fill(&p.IP, IPLoopback)
	fillPort(&p.HTTPPort, DefaultHTTPPort)
	fillPort(&p.HTTPSPort, DefaultHTTPSPort)
	fillPort(&p.DNSPort, DefaultDNSPort)

	return p
}

// dnsLabel is one lowercase DNS label.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Validate checks p, which has its defaults filled; the error is an invalid error naming the setting.
func (p ProxySettings) Validate() error {
	if p.Address != AddressDomain && p.Address != AddressIP {
		return contract.Errorf(contract.Invalid, "address %q must be %s or %s", p.Address, AddressDomain, AddressIP)
	}

	if p.IP != IPLoopback && p.IP != IPLAN {
		return contract.Errorf(contract.Invalid, "ip %q must be %s or %s", p.IP, IPLoopback, IPLAN)
	}

	if !validDomain(p.Domain) {
		return contract.Errorf(contract.Invalid,
			"domain %q must be a DNS suffix such as lo or dev.example.com", p.Domain)
	}

	if p.Host != HostServiceFirst && p.Host != HostWorkspaceFirst {
		return contract.Errorf(
			contract.Invalid,
			"host %q must be %s or %s",
			p.Host,
			HostServiceFirst,
			HostWorkspaceFirst,
		)
	}

	if p.Root != nil && (p.Address != AddressDomain || p.Root.Workspace == "" || p.Root.Service == "") {
		return contract.Errorf(contract.Invalid, "proxy root requires domain mode, workspace and service")
	}
	ports := []struct {
		name string
		port int
	}{{"httpPort", p.HTTPPort}, {"httpsPort", p.HTTPSPort}, {"dnsPort", p.DNSPort}}

	seen := map[int]string{}

	for _, v := range ports {
		if v.port < 1 || v.port > contract.MaxPort {
			return contract.Errorf(contract.Invalid, "%s %d must be between 1 and %d", v.name, v.port, contract.MaxPort)
		}

		if other, dup := seen[v.port]; dup {
			return contract.Errorf(contract.Invalid, "%s and %s are both %d; they need different ports",
				other, v.name, v.port)
		}

		seen[v.port] = v.name
	}

	return nil
}

// NeedsDNS reports whether names under the domain need a DNS server localspace runs: not for localhost, which the
// system resolves, and not in ip mode, which uses no names.
func (p ProxySettings) NeedsDNS() bool {
	return p.Address == AddressDomain && p.Domain != DomainLocalhost
}

// Path is the settings file, whether it exists or not.
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, "config.yaml"), nil
}

const (
	configDirMode  = 0o700
	configFileMode = 0o600
	yamlIndent     = 2
)

// SaveProxy writes p as the proxy section of the settings file and keeps every other section, with its comments.
func SaveProxy(p ProxySettings) error { return saveSection("proxy", p) }

// SaveMCP writes m as the mcp section of the settings file and keeps every other section, with its comments.
func SaveMCP(m MCPSettings) error { return saveSection("mcp", m) }

// SaveUsage writes u as the usage section of the settings file and keeps every other section, with its comments.
func SaveUsage(u UsageSettings) error { return saveSection("usage", u) }

// saveSection writes v as the top-level key of the settings file, keeping the rest of it. A lock beside the file
// holds from the read to the rename, across processes: two writers of different sections (the proxy settings, the
// MCP switch) would otherwise each write back the other's section as it read it, undoing the other's change.
func saveSection(key string, v any) error {
	return updateSection(key, func(_ *yaml.Node) (any, error) { return v, nil })
}

func updateSection(key string, update func(*yaml.Node) (any, error)) error {
	file, err := Path()
	if err != nil {
		return err
	}

	if err = os.MkdirAll(filepath.Dir(file), configDirMode); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(file), err)
	}

	lock := flock.New(file + ".lock")
	if err = lock.Lock(); err != nil {
		return fmt.Errorf("lock %s: %w", file, err)
	}

	defer func() { _ = lock.Unlock() }()

	src, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", file, err)
	}

	var doc yaml.Node
	if err = yaml.Unmarshal(src, &doc); err != nil {
		return contract.Errorf(contract.Invalid, "%s: %w", file, err)
	}

	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}

	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return contract.Errorf(contract.Invalid, "%s: the top level must be a mapping", file)
	}

	old := &yaml.Node{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			old = root.Content[i+1]
			break
		}
	}
	v, err := update(old)
	if err != nil {
		return err
	}
	var section yaml.Node
	if err = section.Encode(v); err != nil {
		return fmt.Errorf("encode the %s settings: %w", key, err)
	}

	setKey(root, key, &section)

	var out bytes.Buffer

	enc := yaml.NewEncoder(&out)
	enc.SetIndent(yamlIndent)

	if err = enc.Encode(&doc); err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}

	if err = enc.Close(); err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}

	return writeFile(file, out.Bytes())
}

// setKey sets key of mapping to value, keeping the key's own comments.
func setKey(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			value.HeadComment = mapping.Content[i+1].HeadComment
			mapping.Content[i+1] = value

			return
		}
	}

	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

// writeFile replaces file atomically, so a crash never leaves half a settings file.
func writeFile(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, configDirMode); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".config-*.yaml")
	if err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}

	defer func() { _ = os.Remove(tmp.Name()) }()

	if err = tmp.Chmod(configFileMode); err == nil {
		_, err = tmp.Write(data)
	}

	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}

	if err = os.Rename(tmp.Name(), file); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}

	return nil
}

func validDomain(domain string) bool {
	if len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}
