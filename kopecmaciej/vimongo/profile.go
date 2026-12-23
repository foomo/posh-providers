package vimongo

import (
	"github.com/foomo/posh-providers/kubernetes/kubectl"
)

// Profile selects a vi-mongo connection and optionally the URL it connects to,
// with a description shown in shell autocompletion.
type Profile struct {
	// Connection is the name of the connection in vi-mongo's config file, passed
	// via --connection-name. Defaults to the profile name.
	Connection string `json:"connection,omitempty" yaml:"connection,omitempty"`
	// URL is exported as VI_MONGO_URL. It only takes effect when the vi-mongo
	// connection sets `url: $VI_MONGO_URL`. With URLForward it is a template in
	// which {addr} is replaced by the forwarded local address.
	URL string `json:"url,omitempty" yaml:"url,omitempty"`
	// URLForward opens a kubectl port-forward to the given target and exports
	// URL, or mongodb://{addr}/?directConnection=true if unset, with {addr} set
	// to its local address. Its cluster, or the profile name if unset, is used
	// as the kubectl cluster name.
	URLForward *kubectl.PortForwardTarget `json:"urlForward,omitempty" yaml:"urlForward,omitempty"`
	// Description is shown in shell autocompletion.
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}
