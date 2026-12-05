package contract

import "context"

// Isolation is how a resource is isolated per workspace.
type Isolation string

const (
	// Instance gives each workspace its own server, run as a container.
	Instance Isolation = "instance"
	// Database gives each workspace its own database on one shared server.
	Database Isolation = "database"
)

// ResourceSpec is one resource of one owner, as the template and the workspace's choices describe it.
type ResourceSpec struct {
	Owner   string `json:"owner"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Image   string `json:"image,omitempty"`
	// Seed is the seed file's absolute path, or "".
	Seed         string    `json:"seed"`
	ReadonlyRole bool      `json:"readonlyRole"`
	Isolation    Isolation `json:"isolation"`
	Template     string    `json:"template"`
}

// Server is a resource's server as the localspace process reaches it.
type Server struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	URL  string `json:"url"`
}

// Address is how one consumer reaches a server.
type Address struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// Provision is where a resource is provided: the engine and server it lives on.
type Provision struct {
	Engine   Engine
	Endpoint string
	// Server is the shared server for database isolation, or the instance's own published address.
	Server Server
	// Unit is the server's container when localspace runs it (the instance, or the shared server).
	Unit Unit
	// Handle is Unit's engine handle.
	Handle Handle
}

// Resource provides one kind of resource.
type Resource interface {
	Isolations() []Isolation
	// DefaultPort is the server's port, such as 5432; 0 for a kind without a server.
	DefaultPort() int
	// Instance is the container to run for instance isolation; nil when there is nothing to run.
	Instance(r ResourceSpec, home string) (*Unit, error)
	// SharedServer is the server localspace runs for database isolation without a server: setting; nil if none.
	SharedServer(version int) (*Unit, error)
	// Provide creates and seeds the resource once its server answers, returning details kept in state.
	Provide(ctx context.Context, r ResourceSpec, p Provision) (map[string]string, error)
	// Attributes are what references may read from the kind (${db.url}), as the template checker knows them.
	Attributes() []string
	// References are the attributes references read, as a consumer at address a sees them.
	References(r ResourceSpec, details map[string]string, a Address) map[string]string
	// Drop removes what Provide created, after checking that the live resource still carries its marker.
	Drop(ctx context.Context, r ResourceSpec, p Provision, details map[string]string) error
}
