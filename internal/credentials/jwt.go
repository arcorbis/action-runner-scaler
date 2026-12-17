package credentials

import (
	"context"
	"crypto/rsa"
	"fmt"
	"log/slog"
	"sync"

	"github.com/actions/scaleset"
	"github.com/golang-jwt/jwt/v5"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// FileJWTProvider signs the JWT of the GitHub App with the key of a file that it reads again at each Token.
// After a good read, a failed read or parse signs with the last good key and warns once per streak of failures.
// It is safe for concurrent use.
type FileJWTProvider struct {
	clientID string
	path     string
	read     func(path string) (Key, error)
	logger   *slog.Logger

	mu      sync.Mutex
	lastKey *rsa.PrivateKey
	failing bool
}

var _ scaleset.JWTProvider = (*FileJWTProvider)(nil)

// NewFileJWTProvider returns a provider that reads the key at path through read, such as ReadKeyFile.
func NewFileJWTProvider(clientID, path string, read func(path string) (Key, error), logger *slog.Logger) *FileJWTProvider {
	return &FileJWTProvider{clientID: clientID, path: path, read: read, logger: logger}
}

// Token returns a JWT signed with the key of the file, else with the last good key, else an error.
func (p *FileJWTProvider) Token(ctx context.Context) (string, error) {
	signer, err := p.signer()
	if err != nil {
		return "", err
	}
	return (&scaleset.SignerJWTProvider{ClientID: p.clientID, Signer: signer}).Token(ctx)
}

func (p *FileJWTProvider) signer() (*rsa.PrivateKey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key, err := p.load()
	if err == nil {
		p.lastKey, p.failing = key, false
		return key, nil
	}
	if p.lastKey == nil {
		return nil, err
	}
	if !p.failing {
		p.failing = true
		p.logger.Warn("key file not read, signing with the last good key", logging.Event(logging.EventKeyFileReadFailed), logging.Error(err))
	}
	return p.lastKey, nil
}

// load reads and parses the file. An error never holds the content.
func (p *FileJWTProvider) load() (*rsa.PrivateKey, error) {
	key, err := p.read(p.path)
	if err != nil {
		return nil, err
	}
	parsed, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(key.Reveal()))
	if err != nil {
		return nil, fmt.Errorf("key file %s: is not an RSA private key", p.path)
	}
	return parsed, nil
}
