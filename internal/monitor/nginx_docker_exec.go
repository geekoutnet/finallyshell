package monitor

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed nginx_docker_runner.py
var nginxDockerRunner string

const nginxDockerFrame = "FINALLYSHELL_NGINX_DOCKER_V1\n"

const nginxDockerRequestLimit = 64 << 10

var (
	ErrNginxDockerRequest = errors.New("invalid managed nginx request")
	ErrNginxDockerReply   = errors.New("managed nginx remote result could not be verified")
)

var nginxDockerEngineID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:-]{2,95}$`)

type NginxDockerAction string

const (
	NginxDockerInstall  NginxDockerAction = "install"
	NginxDockerStart    NginxDockerAction = "start"
	NginxDockerStop     NginxDockerAction = "stop"
	NginxDockerRestart  NginxDockerAction = "restart"
	NginxDockerUpdate   NginxDockerAction = "update"
	NginxDockerSites    NginxDockerAction = "sites"
	NginxDockerRollback NginxDockerAction = "rollback"
)

// NginxDockerRequest carries the exact revision the confirmation saw. The
// caller separately binds it to the current authenticated SSH session.
// Release inputs are selected by the client, never read from a remote label.
type NginxDockerRequest struct {
	ID, EngineID, DeploymentID, ContainerID, ImageID, Revision string
	Action                                                     NginxDockerAction
	Bind                                                       netip.AddrPort
	Running                                                    bool
	Generation                                                 uint64
	NotAfter                                                   int64
	Architecture, Version                                      string
	Sites                                                      []NginxDockerSite
}

type nginxDockerRelease struct {
	Version      string `json:"version"`
	Architecture string `json:"architecture"`
	Manifest     string `json:"manifest"`
	ImageID      string `json:"image_id"`
}

// NginxDockerStableVersion is the version pinned in the client, not the
// current value of a remote tag.
const NginxDockerStableVersion = "1.30.8"

func nginxDockerStableRelease(arch string) (nginxDockerRelease, bool) {
	out := nginxDockerRelease{Version: NginxDockerStableVersion, Architecture: arch}
	switch arch {
	case "amd64":
		out.Manifest = "sha256:0616b208d25086f7a903e993626c56193787307fec4423bf7d3ce77194d2b1c5"
		out.ImageID = "sha256:0f08911480c0dd1430bf13985cd24b372c3d7e4a5e2e81856e8cfdc6f420a60f"
	case "arm64":
		out.Manifest = "sha256:4bd7abff67b3541b9f2ff905196b1f29d204c167c238af6f05f49f2fb061788f"
		out.ImageID = "sha256:1d470c503b923f348600398423c1cd4b0bb0681cc53336ad286704e8df448f82"
	default:
		return nginxDockerRelease{}, false
	}
	return out, true
}

type nginxDockerPayload struct {
	ID           string              `json:"id"`
	EngineID     string              `json:"engine_id"`
	DeploymentID string              `json:"deployment_id"`
	ContainerID  string              `json:"container_id,omitempty"`
	ImageID      string              `json:"image_id,omitempty"`
	Revision     string              `json:"revision,omitempty"`
	Action       NginxDockerAction   `json:"action"`
	Bind         string              `json:"bind,omitempty"`
	Running      bool                `json:"running"`
	Generation   uint64              `json:"generation"`
	NotAfter     int64               `json:"not_after"`
	Release      *nginxDockerRelease `json:"release,omitempty"`
	Config       string              `json:"config,omitempty"`
	NewRevision  string              `json:"new_revision,omitempty"`
	Health       string              `json:"health,omitempty"`
	Sites        []NginxDockerSite   `json:"sites,omitempty"`
}

type NginxDockerOverview struct {
	Code         string              `json:"code"`
	Generation   uint64              `json:"generation,omitempty"`
	EngineID     string              `json:"engine_id,omitempty"`
	Architecture string              `json:"architecture,omitempty"`
	Pending      string              `json:"pending,omitempty"`
	Binding      *NginxDockerBinding `json:"binding,omitempty"`
	Version      string              `json:"version,omitempty"`
	CanRollback  bool                `json:"can_rollback,omitempty"`
	Sites        []NginxDockerSite   `json:"sites,omitempty"`

	// ServerTime is the remote Unix second before Docker probing. SampledAt
	// anchors it to the local monotonic clock at the start of the SSH query.
	ServerTime int64     `json:"server_time"`
	SampledAt  time.Time `json:"-"`
}

type NginxDockerReceipt struct {
	ID       string `json:"id"`
	EngineID string `json:"engine_id"`
	Digest   string `json:"digest"`
	State    string `json:"state"`
	Code     string `json:"code"`
	Phase    string `json:"phase,omitempty"`
}

func nginxDockerHex(s string, size int) bool {
	if len(s) != size || strings.Trim(s, "0") == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' && r < 'a' || r > 'f' {
			return false
		}
	}
	return true
}

func nginxDockerImageID(s string) bool {
	return strings.HasPrefix(s, "sha256:") && nginxDockerHex(s[7:], 64)
}

func (r NginxDockerRequest) payload() ([]byte, error) {
	if r.Generation == 0 || r.NotAfter <= 0 || !nginxDockerHex(r.ID, 32) || !nginxDockerEngineID.MatchString(r.EngineID) || !nginxDockerHex(r.DeploymentID, 32) {
		return nil, ErrNginxDockerRequest
	}
	p := nginxDockerPayload{ID: r.ID, EngineID: r.EngineID, DeploymentID: r.DeploymentID,
		ContainerID: r.ContainerID, ImageID: r.ImageID, Revision: r.Revision, Action: r.Action, Running: r.Running,
		Generation: r.Generation, NotAfter: r.NotAfter}
	if r.Action != NginxDockerInstall {
		if !nginxDockerHex(r.ContainerID, 64) || !nginxDockerImageID(r.ImageID) || !nginxDockerHex(r.Revision, 64) {
			return nil, ErrNginxDockerRequest
		}
	} else if r.ContainerID != "" || r.ImageID != "" || r.Revision != "" || r.Running {
		return nil, ErrNginxDockerRequest
	}
	switch r.Action {
	case NginxDockerInstall:
		if len(r.Sites) != 0 {
			return nil, ErrNginxDockerRequest
		}
		address := ""
		if r.Bind.IsValid() {
			address = r.Bind.String()
		}
		bind, err := NginxDockerBind(address, nil, nil)
		if err != nil {
			return nil, ErrNginxDockerRequest
		}
		p.Bind = bind.String()
	case NginxDockerStart, NginxDockerStop, NginxDockerRestart, NginxDockerUpdate, NginxDockerSites, NginxDockerRollback:
		if r.Bind.IsValid() || r.Action != NginxDockerSites && len(r.Sites) != 0 {
			return nil, ErrNginxDockerRequest
		}
	default:
		return nil, ErrNginxDockerRequest
	}
	if r.Action == NginxDockerInstall || r.Action == NginxDockerUpdate {
		release, ok := nginxDockerStableRelease(r.Architecture)
		if !ok || r.Version != release.Version {
			return nil, ErrNginxDockerRequest
		}
		p.Release = &release
	} else if r.Architecture != "" || r.Version != "" {
		return nil, ErrNginxDockerRequest
	}
	if r.Action == NginxDockerInstall || r.Action == NginxDockerSites {
		var err error
		p.Config, p.NewRevision, p.Health, err = RenderNginxDockerConfig(r.Sites)
		if err != nil {
			return nil, err
		}
		p.Sites = r.Sites
	}
	b, err := json.Marshal(p)
	if err != nil || len(b) > nginxDockerRequestLimit {
		return nil, ErrNginxDockerRequest
	}
	return b, nil
}

func NginxDockerRequestDigest(req NginxDockerRequest) ([32]byte, error) {
	body, err := req.payload()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(body), nil
}

func nginxDockerQuery(ctx context.Context, run func(context.Context, string) (string, string, error), out any, args ...string) error {
	if err := ctx.Err(); err != nil {
		return errors.Join(ErrScriptNotDispatched, err)
	}
	argv := []string{"/usr/bin/env", "-i", "LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin:/usr/local/bin",
		"/usr/bin/python3", "-I", "-B", "-S", "-c", nginxDockerRunner}
	script := "exec " + SystemCommand(append(argv, args...)...) + "\n"
	stdout, stderr, err := run(ctx, script)
	if errors.Is(err, ErrScriptNotDispatched) {
		return ErrScriptNotDispatched
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Do not propagate remote stderr: Docker and image tooling can return
	// addresses, paths, registry details and configuration values there.
	if err != nil || strings.TrimSpace(stderr) != "" || len(stdout) > 256<<10 {
		return ErrNginxDockerReply
	}
	body, ok := strings.CutPrefix(stdout, nginxDockerFrame)
	if !ok {
		return ErrNginxDockerReply
	}
	dec := json.NewDecoder(bytes.NewBufferString(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil || dec.Decode(new(any)) != io.EOF {
		return ErrNginxDockerReply
	}
	return nil
}

func InspectNginxDocker(ctx context.Context, run func(context.Context, string) (string, string, error)) (NginxDockerOverview, error) {
	sampledAt := time.Now()
	var out NginxDockerOverview
	if err := nginxDockerQuery(ctx, run, &out, "inspect"); err != nil {
		return NginxDockerOverview{}, err
	}
	// Use a calendar bound rather than comparing against the local wall clock.
	const maxServerTime = 253402300799 // 9999-12-31 23:59:59 UTC
	if out.ServerTime <= 0 || out.ServerTime > maxServerTime {
		return NginxDockerOverview{}, ErrNginxDockerReply
	}
	switch out.Code {
	case "unavailable", "incompatible":
		if out.EngineID != "" || out.Binding != nil || out.Pending != "" {
			return NginxDockerOverview{}, ErrNginxDockerReply
		}
	case "not_installed", "ok", "blocked", "drifted":
		if out.Generation == 0 || !nginxDockerEngineID.MatchString(out.EngineID) || out.Architecture != "amd64" && out.Architecture != "arm64" ||
			out.Pending != "" && !nginxDockerHex(out.Pending, 32) || (out.Code == "ok") != (out.Binding != nil) {
			return NginxDockerOverview{}, ErrNginxDockerReply
		}
		if b := out.Binding; b != nil {
			if b.EngineID != out.EngineID || !nginxDockerHex(b.DeploymentID, 32) || !nginxDockerHex(b.ContainerID, 64) ||
				!nginxDockerImageID(b.ImageID) || !nginxDockerHex(b.Revision, 64) || !b.Bind.IsValid() {
				return NginxDockerOverview{}, ErrNginxDockerReply
			}
			if _, err := NginxDockerBind(b.Bind.String(), nil, nil); err != nil {
				return NginxDockerOverview{}, ErrNginxDockerReply
			}
		}
	default:
		return NginxDockerOverview{}, ErrNginxDockerReply
	}
	out.SampledAt = sampledAt
	return out, nil
}

func ReadNginxDockerLogs(ctx context.Context, run func(context.Context, string) (string, string, error), b NginxDockerBinding, generation uint64) (string, error) {
	if generation == 0 || !nginxDockerEngineID.MatchString(b.EngineID) || !nginxDockerHex(b.DeploymentID, 32) || !nginxDockerHex(b.ContainerID, 64) || b.Validate() != nil {
		return "", ErrNginxDockerRequest
	}
	var out struct {
		ContainerID string `json:"container_id"`
		Generation  uint64 `json:"generation"`
		Logs        string `json:"logs"`
	}
	err := nginxDockerQuery(ctx, run, &out, "logs", b.EngineID, b.DeploymentID, b.ContainerID, strconv.FormatUint(generation, 10))
	if err != nil {
		return "", err
	}
	if out.ContainerID != b.ContainerID || out.Generation != generation || len(out.Logs) > 72<<10 {
		return "", ErrNginxDockerReply
	}
	return out.Logs, nil
}

func ExecuteNginxDocker(ctx context.Context, run func(context.Context, string) (string, string, error), req NginxDockerRequest) (NginxDockerReceipt, error) {
	body, err := req.payload()
	if err != nil {
		return NginxDockerReceipt{}, err
	}
	digest := sha256.Sum256(body)
	return nginxDockerResult(ctx, run, req.EngineID, req.ID, hex.EncodeToString(digest[:]), "execute", base64.StdEncoding.EncodeToString(body))
}

func ReadNginxDockerReceipt(ctx context.Context, run func(context.Context, string) (string, string, error), engine, id, digest string) (NginxDockerReceipt, error) {
	if !nginxDockerEngineID.MatchString(engine) || !nginxDockerHex(id, 32) || !nginxDockerHex(digest, 64) {
		return NginxDockerReceipt{}, ErrNginxDockerRequest
	}
	return nginxDockerResult(ctx, run, engine, id, digest, "receipt", engine, id, digest)
}

func nginxDockerResult(ctx context.Context, run func(context.Context, string) (string, string, error), engine, id, digest string, args ...string) (NginxDockerReceipt, error) {
	var receipt NginxDockerReceipt
	if err := nginxDockerQuery(ctx, run, &receipt, args...); err != nil {
		return NginxDockerReceipt{}, err
	}
	if receipt.ID != id || receipt.EngineID != engine || receipt.Digest != digest {
		return NginxDockerReceipt{}, ErrNginxDockerReply
	}
	valid := false
	switch receipt.State {
	case "succeeded":
		valid = receipt.Code == "ok"
	case "pending":
		valid = receipt.Code == "pending" || receipt.Code == "unknown"
	case "failed":
		switch receipt.Code {
		case "stale", "conflict", "incompatible", "invalid_config", "candidate_failed", "restored", "not_running":
			valid = true
		}
	}
	if !valid {
		return NginxDockerReceipt{}, ErrNginxDockerReply
	}
	return receipt, nil
}
