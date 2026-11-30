package monitor

import (
	"strings"
	"testing"
)

func TestDockerNginxProxyTemplate(t *testing.T) {
	form := NginxTemplate{Names: []string{"app.example.test"}, Port: 8080, WebSocket: true, ClientMaxBody: "10G"}
	text, err := form.Render()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"client_max_body_size 10g;", "proxy_pass http://127.0.0.1:8080;", "proxy_http_version 1.1;", "proxy_set_header Upgrade $http_upgrade;", `proxy_set_header Connection "upgrade";`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, size := range []string{"1M; include bad", "-1", " 100 mb", "999999999999999999999g"} {
		form.ClientMaxBody = size
		if _, err := form.Render(); err == nil {
			t.Errorf("accepted invalid size %q", size)
		}
	}
}
