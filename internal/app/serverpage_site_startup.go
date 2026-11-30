package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
)

type siteStartupHistory struct {
	path, observed, signer string
}

var errSiteStartupEvidence = errors.New("Nginx startup evidence could not be verified")

func (q *siteReadOnlyQueries) readStartup(a *App, s *Session, scope siteScope, pick func() (string, error), publish func(siteReadOnlyQueryStatus, siteStartupHistory)) bool {
	peer := s.sshPeer
	visible := q.guard(s, scope, true)
	current := func() bool { return !a.Locked() && visible() && s.sshPeer == peer }
	process := scope.process
	if scope.client == nil || peer.Endpoint == "" || peer.Fingerprint == "" || process.PID <= 0 || !current() {
		return false
	}
	read := siteReadOnlyQueryReader(s)
	q.startup.latest = &siteReadOnlyRequest[siteStartupHistory]{scope: scope, current: current, publish: publish, read: func(ctx context.Context) (siteStartupHistory, error) {
		if err := ctx.Err(); err != nil {
			return siteStartupHistory{}, err
		}
		file, err := pick()
		if err != nil || file == "" {
			return siteStartupHistory{}, err
		}
		if err := ctx.Err(); err != nil {
			return siteStartupHistory{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return verifySiteStartup(ctx, read, peer, process, file)
	}}
	q.startup.start(a)
	return true
}

func verifySiteStartup(ctx context.Context, read func(context.Context, string) (string, string, error), peer sshx.PeerIdentity, process monitor.NginxProcess, file string) (siteStartupHistory, error) {
	var history siteStartupHistory
	key, err := config.ReadNginxStartupTrust(peer.Endpoint, peer.Fingerprint)
	if err != nil {
		return history, errSiteStartupEvidence
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > monitor.NginxStartupEvidenceLimit {
		return history, errSiteStartupEvidence
	}
	f, err := os.Open(file)
	if err != nil {
		return history, errSiteStartupEvidence
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = f.Close()
		return history, errSiteStartupEvidence
	}
	data, err := io.ReadAll(io.LimitReader(f, monitor.NginxStartupEvidenceLimit+1))
	_ = f.Close()
	if err != nil || len(data) > monitor.NginxStartupEvidenceLimit {
		return history, errSiteStartupEvidence
	}
	evidence, err := monitor.VerifyNginxStartupEvidence(data, peer.Endpoint, peer.Fingerprint, key, time.Now(), 24*time.Hour)
	if err != nil || ctx.Err() != nil {
		return history, errSiteStartupEvidence
	}
	identity, err := monitor.ReadNginxStartupIdentity(ctx, read, process)
	if err != nil || evidence.Identity != identity || ctx.Err() != nil {
		return history, errSiteStartupEvidence
	}
	// Evaluate the binding again at the end of verification. The result is
	// historical; it does not track later trust changes or grant write access.
	pinned, err := config.ReadNginxStartupTrust(peer.Endpoint, peer.Fingerprint)
	if err != nil || !bytes.Equal(key, pinned) {
		return history, errSiteStartupEvidence
	}
	fingerprint := sha256.Sum256(key)
	return siteStartupHistory{path: evidence.MainConfigPath, observed: evidence.ObservedAt.UTC().Format("2006-01-02 15:04:05 MST"),
		signer: "SHA256:" + base64.RawStdEncoding.EncodeToString(fingerprint[:])}, nil
}
