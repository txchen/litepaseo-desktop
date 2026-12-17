package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const DefaultRegistryURL = "https://registry.npmjs.org"

var exactSemverRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// PairSpec describes a protocol-compatible (litepaseo, @getpaseo/cli) package pair.
type PairSpec struct {
	LitePaseoVersion   string `json:"litepaseoVersion"`
	PaseoCLIVersion    string `json:"paseoCliVersion"`
	ProtocolVersion    string `json:"protocolVersion"`
	LitePaseoIntegrity string `json:"litepaseoIntegrity,omitempty"`
	PaseoCLIIntegrity  string `json:"paseoCliIntegrity,omitempty"`
}

func (p PairSpec) Equal(other PairSpec) bool {
	return p.LitePaseoVersion == other.LitePaseoVersion &&
		p.PaseoCLIVersion == other.PaseoCLIVersion &&
		p.ProtocolVersion == other.ProtocolVersion
}

type npmVersionMetadata struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Dependencies map[string]string `json:"dependencies"`
	Engines      map[string]string `json:"engines"`
	Dist         struct {
		Integrity string `json:"integrity"`
		Tarball   string `json:"tarball"`
	} `json:"dist"`
}

// ResolveCompatibleLatest resolves litepaseo@latest (or a pinned exact version) and its
// protocol-compatible @getpaseo/cli exact version from the npm registry.
func ResolveCompatibleLatest(ctx context.Context, registryURL, pinnedLitePaseoVersion string) (PairSpec, error) {
	if registryURL == "" {
		registryURL = DefaultRegistryURL
	}
	u, err := url.Parse(registryURL)
	if err != nil || (u.Scheme != "https" && u.Host != "127.0.0.1" && !strings.HasPrefix(u.Host, "127.0.0.1:") && u.Hostname() != "localhost") {
		return PairSpec{}, fmt.Errorf("invalid npm registry URL %q: must use HTTPS", registryURL)
	}
	base := strings.TrimRight(registryURL, "/")

	targetRef := "latest"
	if strings.TrimSpace(pinnedLitePaseoVersion) != "" {
		v := strings.TrimSpace(pinnedLitePaseoVersion)
		if !exactSemverRe.MatchString(v) {
			return PairSpec{}, fmt.Errorf("pinned litepaseo version %q must be an exact X.Y.Z semver", v)
		}
		targetRef = v
	}

	lpMeta, err := fetchNPMMetadata(ctx, base+"/litepaseo/"+targetRef)
	if err != nil {
		return PairSpec{}, fmt.Errorf("fetch litepaseo/%s: %w", targetRef, err)
	}
	if !exactSemverRe.MatchString(lpMeta.Version) {
		return PairSpec{}, fmt.Errorf("rejected non-exact litepaseo version %q", lpMeta.Version)
	}

	protoVer := strings.TrimSpace(lpMeta.Dependencies["@getpaseo/protocol"])
	if !exactSemverRe.MatchString(protoVer) {
		return PairSpec{}, fmt.Errorf("litepaseo@%s declares non-exact @getpaseo/protocol dependency %q", lpMeta.Version, protoVer)
	}

	cliMeta, err := fetchNPMMetadata(ctx, base+"/@getpaseo%2fcli/"+protoVer)
	if err != nil {
		return PairSpec{}, fmt.Errorf("fetch @getpaseo/cli@%s: %w", protoVer, err)
	}
	if cliMeta.Version != protoVer {
		return PairSpec{}, fmt.Errorf("@getpaseo/cli version mismatch: got %q, expected %q", cliMeta.Version, protoVer)
	}
	cliProto := strings.TrimSpace(cliMeta.Dependencies["@getpaseo/protocol"])
	if cliProto != protoVer {
		return PairSpec{}, fmt.Errorf("@getpaseo/cli@%s requires protocol %q, expected %q", cliMeta.Version, cliProto, protoVer)
	}

	return PairSpec{
		LitePaseoVersion:   lpMeta.Version,
		PaseoCLIVersion:    cliMeta.Version,
		ProtocolVersion:    protoVer,
		LitePaseoIntegrity: lpMeta.Dist.Integrity,
		PaseoCLIIntegrity:  cliMeta.Dist.Integrity,
	}, nil
}

func fetchNPMMetadata(ctx context.Context, rawURL string) (npmVersionMetadata, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return npmVersionMetadata{}, err
	}
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return npmVersionMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return npmVersionMetadata{}, fmt.Errorf("registry returned HTTP %d", resp.StatusCode)
	}

	const maxMetaBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetaBytes))
	if err != nil {
		return npmVersionMetadata{}, err
	}
	var meta npmVersionMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return npmVersionMetadata{}, fmt.Errorf("decode npm metadata: %w", err)
	}
	return meta, nil
}
