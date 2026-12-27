// Package grpcx creates gRPC servers and clients with the security, timeout and
// logging rules shared by all services.
package grpcx

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/homepage408/golang-microservices/pkg/config"
)

// TLSConfig points to the certificate of this service and the CA that signs
// the certificates of all services. A certificate names its service in the DNS
// SAN, for example "auth-service".
type TLSConfig struct {
	CertFile string `env:"TLS_CERT_FILE"`
	KeyFile  string `env:"TLS_KEY_FILE"`
	CAFile   string `env:"TLS_CA_FILE"`
}

// Enabled reports whether mutual TLS is configured.
func (c TLSConfig) Enabled() bool { return c != TLSConfig{} }

// Validate checks the settings for the given environment. Services trust the
// user ID sent by their caller, so mutual TLS is mandatory outside local.
func (c TLSConfig) Validate(env config.Environment) error {
	complete := c.CertFile != "" && c.KeyFile != "" && c.CAFile != ""
	switch {
	case !complete && c.Enabled():
		return errors.New("TLS_CERT_FILE, TLS_KEY_FILE and TLS_CA_FILE must be set together")
	case !complete && !env.IsLocal():
		return fmt.Errorf("TLS_CERT_FILE, TLS_KEY_FILE and TLS_CA_FILE are required when ENV=%s", env)
	}
	return nil
}

func (c TLSConfig) load() (tls.Certificate, *x509.CertPool, error) {
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("load certificate: %w", err)
	}
	pem, err := os.ReadFile(c.CAFile)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("read CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return tls.Certificate{}, nil, fmt.Errorf("no certificate found in %s", c.CAFile)
	}
	return cert, pool, nil
}

func (c TLSConfig) serverCredentials() (credentials.TransportCredentials, error) {
	if !c.Enabled() {
		return insecure.NewCredentials(), nil
	}
	cert, pool, err := c.load()
	if err != nil {
		return nil, err
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}), nil
}

func (c TLSConfig) clientCredentials(service string) (credentials.TransportCredentials, error) {
	if !c.Enabled() {
		return insecure.NewCredentials(), nil
	}
	cert, pool, err := c.load()
	if err != nil {
		return nil, err
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		// Checks the name of the service, whatever address it runs on.
		ServerName: service,
	}), nil
}
