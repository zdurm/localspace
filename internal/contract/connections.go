package contract

type ConnectionMode string

const (
	ConnectionAuto   ConnectionMode = "auto"
	ConnectionLocal  ConnectionMode = "local"
	ConnectionRemote ConnectionMode = "remote"
)

type ConnectionLocalTarget struct {
	Scheme string `json:"scheme,omitempty" yaml:"scheme,omitempty"`

	Workspace string            `json:"workspace" yaml:"workspace"`
	Service   string            `json:"service" yaml:"service"`
	Start     bool              `json:"start" yaml:"start,omitempty"`
	Values    map[string]string `json:"values,omitempty" yaml:"values,omitempty"`
}

type ConnectionRemoteTarget struct {
	URL    string            `json:"url" yaml:"url"`
	Values map[string]string `json:"values,omitempty" yaml:"values,omitempty"`
}

type ConnectionSpec struct {
	Mode   ConnectionMode         `json:"mode" yaml:"mode,omitempty"`
	Local  ConnectionLocalTarget  `json:"local" yaml:"local"`
	Remote ConnectionRemoteTarget `json:"remote" yaml:"remote,omitempty"`
}

type ConnectionModeChange struct {
	Name      string         `json:"name"`
	Mode      ConnectionMode `json:"mode"`
	Workspace string         `json:"workspace,omitempty"`
}

type ConnectionConsumer struct {
	Restart       bool   `json:"restart"`
	AppliedSource string `json:"appliedSource,omitempty"`

	Workspace string `json:"workspace"`
	Service   string `json:"service"`
	Running   bool   `json:"running"`
}

// ConnectionState describes the selection for the next service start, never credential values.
type ConnectionState struct {
	StartOnDemand bool `json:"startOnDemand"`

	Name             string               `json:"name"`
	Mode             ConnectionMode       `json:"mode"`
	Inherited        bool                 `json:"inherited"`
	Source           string               `json:"source"`
	URL              string               `json:"url,omitempty"`
	LocalWorkspace   string               `json:"localWorkspace"`
	LocalService     string               `json:"localService"`
	RemoteConfigured bool                 `json:"remoteConfigured"`
	Problem          string               `json:"problem,omitempty"`
	Consumers        []ConnectionConsumer `json:"consumers"`
}

type ConnectionChangeResult struct {
	Connections []ConnectionState    `json:"connections"`
	Restart     []ConnectionConsumer `json:"restart"`
}
