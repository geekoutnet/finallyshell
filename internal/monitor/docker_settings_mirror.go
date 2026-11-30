package monitor

import (
	"encoding/json"
	"strings"
)

type DockerMirrorProbe struct {
	URL    string `json:"url"`
	Status string `json:"status"`
	Millis int64  `json:"ms"`
}

func ParseMirrorProbes(raw string) ([]DockerMirrorProbe, error) {
	var results []DockerMirrorProbe
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		var result DockerMirrorProbe
		if json.Unmarshal([]byte(line), &result) != nil || !validDockerHTTPS(result.URL) || result.Status == "" || result.Millis < 0 {
			return nil, ErrDockerResourceInput
		}
		results = append(results, result)
	}
	return results, nil
}

func MirrorCheckScript(mirrors []string) (string, error) {
	if !ValidDockerMirrorList(mirrors) {
		return "", ErrDockerResourceInput
	}
	script := "exec python3 '-c' " + dockerQuote(mirrorProbePython)
	for _, mirror := range mirrors {
		script += " " + dockerQuote(mirror)
	}
	return script, nil
}

func ValidDockerMirrorList(mirrors []string) bool {
	if len(mirrors) == 0 || len(mirrors) > 100 {
		return false
	}
	for _, mirror := range mirrors {
		if !validDockerHTTPS(mirror) {
			return false
		}
	}
	return true
}

const mirrorProbePython = `import concurrent.futures, json, re, sys, time, urllib.error, urllib.parse, urllib.request

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None

opener = urllib.request.build_opener(NoRedirect())
accept = ', '.join(['application/vnd.oci.image.index.v1+json', 'application/vnd.oci.image.manifest.v1+json',
                    'application/vnd.docker.distribution.manifest.list.v2+json', 'application/vnd.docker.distribution.manifest.v2+json'])

def fetch(url, headers=None):
    req = urllib.request.Request(url, headers=headers or {})
    try:
        return opener.open(req, timeout=5)
    except urllib.error.HTTPError as err:
        return err

def check(url):
    start = time.monotonic()
    headers = {'Accept': accept}
    status = 'connect'
    mirror = url.rstrip('/')
    try:
        with fetch(mirror + '/v2/') as response:
            challenge = response.headers.get('WWW-Authenticate', '') if response.code == 401 else ''
        if challenge.lower().startswith('bearer '):
            params = dict(re.findall(r'([\w-]+)="([^"\r\n]+)"', challenge[7:]))
            realm = urllib.parse.urlsplit(params.get('realm', ''))
            origin = urllib.parse.urlsplit(url)
            allowed = realm.netloc.lower() == origin.netloc.lower() or (
                origin.netloc.lower() == 'registry-1.docker.io' and realm.netloc.lower() == 'auth.docker.io')
            if realm.scheme != 'https' or not allowed or realm.fragment:
                raise ValueError('auth')
            query = urllib.parse.parse_qsl(realm.query)
            query.extend([('service', params.get('service', '')), ('scope', 'repository:library/nginx:pull')])
            with fetch(realm._replace(query=urllib.parse.urlencode(query)).geturl()) as response:
                if response.code != 200:
                    raise ValueError('auth')
                body = json.loads(response.read(65536))
                token = body.get('token') or body.get('access_token')
                if not isinstance(token, str) or not re.fullmatch(r'[\x21-\x7e]+', token):
                    raise ValueError('auth')
                headers['Authorization'] = 'Bearer ' + token
        with fetch(mirror + '/v2/library/nginx/manifests/latest', headers) as response:
            status = 'ok' if response.code == 200 else str(response.code)
    except (ValueError, AttributeError, TypeError):
        status = 'auth'
    except (OSError, urllib.error.URLError):
        pass
    return {'url': url, 'status': status, 'ms': round((time.monotonic() - start) * 1000)}

with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
    for result in pool.map(check, sys.argv[1:]):
        print(json.dumps(result), flush=True)
`
