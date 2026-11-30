package monitor

import (
	"errors"
	"strings"
)

// ParseCtrRun imports literal shell words. The form builds a fresh command
// from the result; the pasted text is never sent to the server.
func ParseCtrRun(text string) (CtrConfig, error) {
	invalid := CtrConfigError("import")
	words, err := ctrRunWords(text)
	if err != nil || len(words) < 3 || (words[0] != "docker" && words[0] != "podman") || words[1] != "run" {
		return CtrConfig{}, invalid
	}
	c := CtrConfig{Pull: true, Restart: "unless-stopped"}
	values := map[string]*string{
		"--name": &c.Name, "--restart": &c.Restart, "--network": &c.Network, "--net": &c.Network,
		"--ip": &c.IPv4, "--ip6": &c.IPv6, "--memory": &c.Memory, "-m": &c.Memory, "--memory-reservation": &c.MemoryReservation,
		"--memory-swap": &c.MemorySwap, "--cpus": &c.CPUs, "--cpu-shares": &c.Shares, "-c": &c.Shares,
		"--gpus": &c.GPUs, "--user": &c.User, "-u": &c.User, "--hostname": &c.Hostname, "-h": &c.Hostname,
		"--workdir": &c.WorkDir, "-w": &c.WorkDir, "--log-driver": &c.LogDriver,
	}
	lists := map[string]*[]string{
		"--env": &c.Env, "-e": &c.Env, "--label": &c.Labels, "-l": &c.Labels, "--network-alias": &c.Aliases,
		"--cap-add": &c.CapAdd, "--cap-drop": &c.CapDrop, "--log-opt": &c.LogOptions,
	}
	flags := map[string]*bool{
		"-i": &c.Stdin, "--interactive": &c.Stdin, "-t": &c.TTY, "--tty": &c.TTY, "--rm": &c.AutoRemove,
		"--init": &c.Init, "--privileged": &c.Privileged, "--publish-all": &c.PublishAll, "-P": &c.PublishAll,
	}
	words = words[2:]
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		flag, value, explicit := strings.Cut(words[0], "=")
		words = words[1:]
		if flag == "--" && !explicit {
			break
		}
		if !explicit && len(flag) > 2 && flag[1] != '-' && strings.Trim(flag[1:], "ditP") == "" {
			for _, letter := range flag[1:] {
				if field := flags["-"+string(letter)]; field != nil {
					*field = true
				}
			}
			continue
		}
		if field := flags[flag]; field != nil || flag == "-d" || flag == "--detach" {
			if explicit && value != "true" && value != "false" {
				return CtrConfig{}, invalid
			}
			if field != nil {
				*field = !explicit || value == "true"
			}
			continue
		}
		if !explicit && len(flag) > 2 && flag[1] != '-' {
			flag, value, explicit = flag[:2], flag[2:], true
		}
		if !explicit {
			if len(words) == 0 {
				return CtrConfig{}, invalid
			}
			value, words = words[0], words[1:]
		}
		if field := values[flag]; field != nil {
			*field = value
			continue
		}
		if field := lists[flag]; field != nil {
			*field = append(*field, value)
			continue
		}
		switch flag {
		case "--entrypoint":
			c.Entrypoint = []string{value}
		case "--pull":
			if value != "never" && value != "missing" && value != "always" {
				return CtrConfig{}, invalid
			}
			c.Pull, c.PullAlways = value != "never", value == "always"
		case "-p", "--publish":
			port, ok := ctrImportedPort(value)
			if !ok {
				return CtrConfig{}, CtrConfigError("ports")
			}
			c.Ports = append(c.Ports, port)
		case "-v", "--volume", "--device":
			parts := strings.Split(value, ":")
			if flag == "--device" && len(parts) == 1 {
				parts = append(parts, parts[0])
			}
			if len(parts) < 2 || len(parts) > 3 {
				return CtrConfig{}, invalid
			}
			mode := ""
			if len(parts) == 3 {
				mode = parts[2]
			}
			if flag == "--device" {
				c.Devices = append(c.Devices, CtrDevice{parts[0], parts[1], mode})
			} else if mode == "" || mode == "ro" || mode == "rw" {
				c.Mounts = append(c.Mounts, CtrMount{parts[0], parts[1], mode == "ro"})
			} else {
				return CtrConfig{}, CtrConfigError("mounts")
			}
		default:
			return CtrConfig{}, invalid
		}
	}
	if len(words) == 0 {
		return CtrConfig{}, invalid
	}
	c.Image, c.Command = words[0], words[1:]
	if c.AutoRemove {
		c.Restart = "no"
	}
	check := c
	if check.Name == "" {
		check.Name = "imported"
	}
	if err := check.validate(); err != nil {
		return CtrConfig{}, err
	}
	return c, nil
}

func ctrImportedPort(value string) (CtrPort, bool) {
	address, proto, _ := strings.Cut(value, "/")
	if proto == "" {
		proto = "tcp"
	}
	p := CtrPort{IP: "127.0.0.1", Protocol: proto, Container: address}
	if i := strings.LastIndexByte(address, ':'); i >= 0 {
		p.Container, p.Host = address[i+1:], address[:i]
		if j := strings.LastIndexByte(p.Host, ':'); j >= 0 {
			p.IP, p.Host = strings.Trim(p.Host[:j], "[]"), p.Host[j+1:]
			if p.IP == "" {
				p.IP = "127.0.0.1"
			}
		}
	}
	return p, ctrPortNumber(p.Container) && (p.Host == "" || ctrPortNumber(p.Host))
}

func ctrRunWords(text string) ([]string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	var words []string
	var word strings.Builder
	var quote byte
	started := false
	invalid := errors.New("expected a single command with literal arguments")
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case ch == '\\' && quote != '\'':
			i++
			if i == len(text) {
				return nil, invalid
			}
			if text[i] != '\n' {
				if quote == '"' && !strings.ContainsRune("$`\"\\", rune(text[i])) {
					word.WriteByte('\\')
				}
				word.WriteByte(text[i])
				started = true
			}
		case quote != 0:
			if ch == quote {
				quote = 0
			} else if quote == '"' && (ch == '$' || ch == '`') {
				return nil, invalid
			} else {
				word.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote, started = ch, true
		case ch == ' ' || ch == '\t':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		case strings.ContainsRune("\x00\r\n;&|<>`()$", rune(ch)) || ch == '#' && !started:
			return nil, invalid
		default:
			word.WriteByte(ch)
			started = true
		}
	}
	if quote != 0 {
		return nil, invalid
	}
	if started {
		words = append(words, word.String())
	}
	return words, nil
}
