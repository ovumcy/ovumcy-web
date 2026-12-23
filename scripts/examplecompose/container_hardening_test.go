package examplecompose

import (
	"fmt"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The container hardening every shipped compose file carries. Each of these is
// one line an edit can drop or widen with every other check still green; this
// file is the guard that notices.

var (
	topLevelKey      = regexp.MustCompile(`(?m)^([A-Za-z_]+):\s*$`)
	serviceName      = regexp.MustCompile(`^  ([A-Za-z0-9_-]+):`)
	noNewPrivileges  = regexp.MustCompile(`(?m)^\s+-\s*no-new-privileges:true\s*$`)
	capDropAll       = regexp.MustCompile(`(?m)^    cap_drop:\s*\n\s+-\s*ALL\s*$`)
	readOnlyRoot     = regexp.MustCompile(`(?m)^    read_only:\s*true\s*$`)
	logRotation      = regexp.MustCompile(`(?m)^    logging:\s*\n      driver:\s*json-file\s*\n      options:\s*\n        max-size:\s*"10m"\s*\n        max-file:\s*"5"\s*$`)
	capAddHead       = regexp.MustCompile(`^    cap_add:\s*$`)
	listItem         = regexp.MustCompile(`^\s{6}-\s*([A-Z_]+)\s*(#.*)?$`)
	anyServiceHeader = regexp.MustCompile(`(?m)^  [^\s#][^\n]*$`)
	composeLikeName  = regexp.MustCompile(`^(docker-)?compose(\.[^.]+)?\.ya?ml$`)
	ipv4Address      = regexp.MustCompile(`(?m)^\s+ipv4_address:\s*(\S+)\s*$`)
	subnetLine       = regexp.MustCompile(`(?m)^\s+-\s*subnet:\s*(\S+)\s*$`)
	ipRangeLine      = regexp.MustCompile(`(?m)^\s+ip_range:\s*(\S+)\s*$`)
	serverTokensOff  = regexp.MustCompile(`(?m)^\s*server_tokens\s+off;`)
	forwardedHostSet = regexp.MustCompile(`(?m)^\s*proxy_set_header\s+X-Forwarded-Host\s+\$host;`)
	privilegedKey    = regexp.MustCompile(`(?m)^\s+["']?privileged["']?\s*:\s*(.*?)\s*$`)
	namespaceKey     = regexp.MustCompile(`(?m)^\s+["']?(network_mode|pid|ipc|uts|userns_mode|cgroup)["']?\s*:\s*(.*?)\s*$`)
	mergeKey         = regexp.MustCompile(`(?m)^\s+["']?<<["']?\s*:`)
	securityOptHead  = regexp.MustCompile(`^    security_opt:\s*$`)
	securityOptItem  = regexp.MustCompile(`^\s{6}-\s*(\S+?)\s*$`)
	resourceCeilings = map[string]*regexp.Regexp{
		"mem_limit":  regexp.MustCompile(`(?m)^    mem_limit:\s*\S+`),
		"pids_limit": regexp.MustCompile(`(?m)^    pids_limit:\s*\S+`),
		"cpus":       regexp.MustCompile(`(?m)^    cpus:\s*\S+`),
	}
)

// allowedCapAdd is the whole set each service may add back after dropping ALL.
// The nginx master reads the TLS key as root WITHOUT DAC_OVERRIDE, which is why
// the runbook has the operator give the key to root.
var allowedCapAdd = map[string]map[string]bool{
	"ovumcy":   {},
	"postgres": {"CHOWN": true, "DAC_OVERRIDE": true, "FOWNER": true, "SETGID": true, "SETUID": true},
	"caddy":    {"NET_BIND_SERVICE": true},
	"traefik":  {"NET_BIND_SERVICE": true},
	"nginx":    {"CHOWN": true, "NET_BIND_SERVICE": true, "SETGID": true, "SETUID": true},
}

func topLevelBlocks(content string) map[string]string {
	blocks := map[string]string{}
	headers := topLevelKey.FindAllStringSubmatchIndex(content, -1)
	for i, header := range headers {
		end := len(content)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		blocks[content[header[2]:header[3]]] = content[header[1]:end]
	}
	return blocks
}

func serviceBodies(services string) map[string]string {
	bodies := map[string]string{}
	headers := serviceHeader.FindAllStringIndex(services, -1)
	for i, header := range headers {
		end := len(services)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		name := serviceName.FindStringSubmatch(services[header[0]:header[1]])[1]
		bodies[name] = services[header[1]:end]
	}
	return bodies
}

// capAddSet fails closed: a cap_add spelling it cannot read (flow form, a
// comment on the key, an item at another indentation) is a problem, never an
// empty set.
func capAddSet(body string) (caps []string, unreadable []string) {
	inBlock := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case capAddHead.MatchString(line):
			inBlock = true
		case strings.HasPrefix(trimmed, "cap_add"):
			unreadable = append(unreadable, trimmed)
		case !inBlock:
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case listItem.MatchString(line):
			caps = append(caps, listItem.FindStringSubmatch(line)[1])
		case indent <= 4:
			inBlock = false
		default:
			unreadable = append(unreadable, trimmed)
		}
	}
	return caps, unreadable
}

// securityOptProblems fails closed like capAddSet: the only item accepted is
// no-new-privileges:true; seccomp or apparmor unconfined, or any spelling it
// cannot read, is a problem.
func securityOptProblems(body string) (problems []string) {
	inBlock := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case securityOptHead.MatchString(line):
			inBlock = true
		case strings.HasPrefix(strings.Trim(trimmed, `"'`), "security_opt"):
			problems = append(problems, fmt.Sprintf("cannot read security_opt line %q; write it as a block list at six spaces", trimmed))
		case !inBlock:
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case securityOptItem.MatchString(line):
			if item := securityOptItem.FindStringSubmatch(line)[1]; item != "no-new-privileges:true" {
				problems = append(problems, fmt.Sprintf("security_opt item %q; only no-new-privileges:true is accepted", item))
			}
		case indent <= 4:
			inBlock = false
		default:
			problems = append(problems, fmt.Sprintf("cannot read security_opt line %q", trimmed))
		}
	}
	return problems
}

// hardeningInput is one compose file as the operator receives it. proxy names
// the reverse-proxy service of a proxy stack ("" for the others); nginxConf is
// the stack's nginx.conf when it has one.
type hardeningInput struct {
	path      string
	content   string
	limits    bool
	proxy     string
	nginxConf string
}

func judgeHardening(in hardeningInput) (problems []string) {
	fail := func(format string, args ...any) {
		problems = append(problems, in.path+": "+fmt.Sprintf(format, args...))
	}
	blocks := topLevelBlocks(in.content)
	services := serviceBodies(blocks["services"])
	if all, read := len(anyServiceHeader.FindAllString(blocks["services"], -1)), len(services); all != read {
		fail("%d lines open a service at two-space indentation but only %d read as a plain `name:` header; a comment or anchor on a header merges that service into the one before it", all, read)
	}
	if len(services) == 0 {
		fail("no services were read")
		return problems
	}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := services[name]
		if !noNewPrivileges.MatchString(body) {
			fail("service %s lost `no-new-privileges:true`", name)
		}
		if !capDropAll.MatchString(body) {
			fail("service %s no longer drops ALL capabilities", name)
		}
		if !readOnlyRoot.MatchString(body) {
			fail("service %s lost `read_only: true`", name)
		}
		// The container log is the only place the security lines land; an
		// unbounded one fills the disk, and one rotated too small loses them.
		if !logRotation.MatchString(body) {
			fail("service %s lost its json-file log rotation (max-size \"10m\", max-file \"5\")", name)
		}
		// Any value but a literal false is refused: `privileged` undoes cap_drop
		// and device isolation, and a spelling this reads wrong must not pass.
		for _, match := range privilegedKey.FindAllStringSubmatch(body, -1) {
			if match[1] != "false" {
				fail("service %s sets `privileged: %s`; only `privileged: false` is accepted", name, match[1])
			}
		}
		// host, service: and container: modes all join a namespace outside the
		// container, so the key itself is refused whatever its value.
		for _, match := range namespaceKey.FindAllStringSubmatch(body, -1) {
			fail("service %s sets `%s: %s`; a service keeps its own namespaces and joins only the networks the file declares", name, match[1], match[2])
		}
		// A merge key imports keys from a block this guard does not read.
		if mergeKey.MatchString(body) {
			fail("service %s uses a `<<:` merge key; write its keys out in the service itself", name)
		}
		for _, opt := range securityOptProblems(body) {
			fail("service %s: %s", name, opt)
		}
		if in.limits {
			for _, key := range []string{"cpus", "mem_limit", "pids_limit"} {
				if !resourceCeilings[key].MatchString(body) {
					fail("service %s lost its %s ceiling", name, key)
				}
			}
		}
		allowed, known := allowedCapAdd[name]
		if !known {
			fail("service %s has no capability allowlist in this guard; add one", name)
			continue
		}
		capabilities, unreadable := capAddSet(body)
		for _, line := range unreadable {
			fail("service %s: cannot read cap_add line %q; write it as a block list at six spaces", name, line)
		}
		for _, capability := range capabilities {
			if !allowed[capability] {
				fail("service %s adds capability %s, beyond its allowlist", name, capability)
			}
		}
	}

	if in.proxy == "" {
		return problems
	}
	proxyBody, ok := services[in.proxy]
	if !ok {
		fail("no %s service", in.proxy)
		return problems
	}
	proxyAddress := ipv4Address.FindStringSubmatch(proxyBody)
	if proxyAddress == nil {
		fail("service %s has no fixed ipv4_address", in.proxy)
		return problems
	}
	env, _, err := parseOvumcyEnvironment(in.content)
	if err != nil {
		fail("read the ovumcy environment: %v", err)
		return problems
	}
	if want := proxyAddress[1] + "/32"; env["TRUSTED_PROXIES"] != want {
		fail("TRUSTED_PROXIES is %q, want exactly the proxy's own address %s: a wider range lets any container on the network name any client address", env["TRUSTED_PROXIES"], want)
	}

	networks := blocks["networks"]
	subnetMatch := subnetLine.FindStringSubmatch(networks)
	rangeMatch := ipRangeLine.FindStringSubmatch(networks)
	if subnetMatch == nil || rangeMatch == nil {
		fail("the network declares no subnet or no ip_range, so an automatic address can take a fixed one while its owner is down")
		return problems
	}
	subnet, errSubnet := netip.ParsePrefix(subnetMatch[1])
	autoRange, errRange := netip.ParsePrefix(rangeMatch[1])
	if errSubnet != nil || errRange != nil {
		fail("unparseable subnet %q or ip_range %q", subnetMatch[1], rangeMatch[1])
		return problems
	}
	if !subnet.Contains(autoRange.Addr()) || autoRange.Bits() < subnet.Bits() {
		fail("ip_range %s lies outside subnet %s", autoRange, subnet)
	}
	for _, match := range ipv4Address.FindAllStringSubmatch(in.content, -1) {
		address, err := netip.ParseAddr(match[1])
		if err != nil {
			fail("unparseable ipv4_address %q", match[1])
			continue
		}
		if !subnet.Contains(address) || autoRange.Contains(address) {
			fail("fixed address %s must sit in subnet %s and outside ip_range %s", address, subnet, autoRange)
		}
	}

	if in.proxy == "nginx" && !serverTokensOff.MatchString(in.nginxConf) {
		fail("nginx.conf lost `server_tokens off;`")
	}
	// ASVS V4.1.3: nginx passes a visitor's own X-Forwarded-Host on unless told
	// otherwise. Caddy and Traefik replace it by themselves.
	if in.proxy == "nginx" && !forwardedHostSet.MatchString(in.nginxConf) {
		fail("nginx.conf does not overwrite X-Forwarded-Host")
	}
	return problems
}

func loadHardeningInputs(t *testing.T, root string) []hardeningInput {
	t.Helper()
	read := func(rel string) string {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return strings.ReplaceAll(string(content), "\r\n", "\n")
	}
	// The root compose file keeps its ceilings commented out for the operator to
	// size; every example stack ships them set.
	inputs := []hardeningInput{{path: "docker-compose.yml", content: read("docker-compose.yml")}}
	err := filepath.WalkDir(filepath.Join(root, "docs", "examples"), func(file string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if entry.Name() != "docker-compose.yml" {
			if composeLikeName.MatchString(entry.Name()) {
				t.Errorf("%s is a compose file this guard does not judge; name it docker-compose.yml or extend the guard", file)
			}
			return nil
		}
		rel, _ := filepath.Rel(root, file)
		rel = filepath.ToSlash(rel)
		in := hardeningInput{path: rel, content: read(rel), limits: true}
		if dir := path.Dir(rel); path.Dir(dir) == "docs/examples/reverse-proxy" {
			in.proxy = strings.TrimSuffix(path.Base(dir), "-postgres")
			if in.proxy == "nginx" {
				in.nginxConf = read(dir + "/nginx.conf")
			}
		}
		inputs = append(inputs, in)
		return nil
	})
	if err != nil {
		t.Fatalf("walk docs/examples: %v", err)
	}
	return inputs
}

func TestEveryShippedComposeFileKeepsItsContainerHardening(t *testing.T) {
	inputs := loadHardeningInputs(t, repoRoot(t))
	judged := map[string]string{}
	for _, in := range inputs {
		judged[in.path] = in.proxy
		for _, problem := range judgeHardening(in) {
			t.Error(problem)
		}
	}
	for file, proxy := range map[string]string{
		"docker-compose.yml":                                              "",
		"docs/examples/postgres/docker-compose.yml":                       "",
		"docs/examples/reverse-proxy/caddy/docker-compose.yml":            "caddy",
		"docs/examples/reverse-proxy/caddy-postgres/docker-compose.yml":   "caddy",
		"docs/examples/reverse-proxy/nginx/docker-compose.yml":            "nginx",
		"docs/examples/reverse-proxy/nginx-postgres/docker-compose.yml":   "nginx",
		"docs/examples/reverse-proxy/traefik/docker-compose.yml":          "traefik",
		"docs/examples/reverse-proxy/traefik-postgres/docker-compose.yml": "traefik",
	} {
		got, ok := judged[file]
		if !ok {
			t.Errorf("the hardening scan did not judge %s", file)
		} else if got != proxy {
			t.Errorf("%s was judged as proxy %q, want %q", file, got, proxy)
		}
	}
}

// Each mutation is a one-line regression the guard must refuse, applied to the
// shipped nginx stack, so a judge that reads nothing cannot pass.
func TestContainerHardeningJudgeRefusesEachRegression(t *testing.T) {
	root := repoRoot(t)
	var nginx hardeningInput
	for _, in := range loadHardeningInputs(t, root) {
		if in.path == "docs/examples/reverse-proxy/nginx/docker-compose.yml" {
			nginx = in
		}
	}
	if nginx.path == "" {
		t.Fatal("the nginx stack was not loaded")
	}
	if problems := judgeHardening(nginx); len(problems) != 0 {
		t.Fatalf("the shipped nginx stack is refused: %v", problems)
	}

	cases := []struct {
		name, old, new string
		conf           bool
		want           string
	}{
		{"trusted proxy widened to the subnet", "TRUSTED_PROXIES: 172.30.0.10/32", "TRUSTED_PROXIES: 172.30.0.8/29", false, "TRUSTED_PROXIES"},
		{"ip_range removed", "          ip_range: 172.30.0.12/30\n", "", false, "ip_range"},
		{"ip_range covers the proxy", "ip_range: 172.30.0.12/30", "ip_range: 172.30.0.8/29", false, "outside ip_range"},
		{"read-only root dropped", "    read_only: true\n", "", false, "read_only"},
		{"cap_drop ALL dropped", "    cap_drop:\n      - ALL\n", "", false, "drops ALL"},
		{"no-new-privileges dropped", "      - no-new-privileges:true\n", "", false, "no-new-privileges"},
		{"memory ceiling dropped", "    mem_limit: 512m\n", "", false, "mem_limit"},
		{"log rotation dropped", "    logging:\n      driver: json-file\n      options:\n        max-size: \"10m\"\n        max-file: \"5\"\n", "", false, "log rotation"},
		{"log rotation widened", "        max-file: \"5\"\n", "        max-file: \"50\"\n", false, "log rotation"},
		{"DAC_OVERRIDE added to nginx", "      - CHOWN\n      - NET_BIND_SERVICE", "      - CHOWN\n      - DAC_OVERRIDE\n      - NET_BIND_SERVICE", false, "DAC_OVERRIDE"},
		{"capability added in flow form", "    cap_add:\n      - CHOWN\n", "    cap_add: [SYS_ADMIN]\n    cap_add_x:\n      - CHOWN\n", false, "cannot read cap_add"},
		{"capability added after a commented item", "      - SETUID\n", "      - SETUID # workers\n      - SYS_ADMIN\n", false, "SYS_ADMIN"},
		{"app made privileged", "    read_only: true\n", "    read_only: true\n    privileged: true\n", false, "privileged: true"},
		{"app made privileged with a quoted value", "    read_only: true\n", "    read_only: true\n    privileged: \"true\" # debug\n", false, "privileged:"},
		{"app on the host network", "    read_only: true\n", "    read_only: true\n    network_mode: host\n", false, "network_mode: host"},
		{"app on the host network, quoted key", "    read_only: true\n", "    read_only: true\n    \"network_mode\": \"host\"\n", false, "network_mode:"},
		{"app in the host pid namespace", "    read_only: true\n", "    read_only: true\n    pid: host\n", false, "pid: host"},
		{"app in the host ipc namespace", "    read_only: true\n", "    read_only: true\n    ipc: host\n", false, "ipc: host"},
		{"app in the host user namespace", "    read_only: true\n", "    read_only: true\n    userns_mode: host\n", false, "userns_mode: host"},
		{"privileged through a merge key", "    read_only: true\n", "    read_only: true\n    <<: *common\n", false, "merge key"},
		{"seccomp unconfined", "      - no-new-privileges:true\n", "      - no-new-privileges:true\n      - seccomp:unconfined\n", false, "seccomp:unconfined"},
		{"security_opt in flow form", "      - no-new-privileges:true\n", "      - no-new-privileges:true\n    security_opt: [apparmor:unconfined]\n", false, "cannot read security_opt"},
		{"service header with a comment", "  nginx:\n", "  nginx: # proxy\n", false, "two-space indentation"},
		{"server_tokens turned on", "server_tokens off;", "server_tokens on;", true, "server_tokens"},
		{"visitor's forwarded host passed on", "        proxy_set_header X-Forwarded-Host $host;\n", "", true, "X-Forwarded-Host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mutated := nginx
			target := &mutated.content
			if c.conf {
				target = &mutated.nginxConf
			}
			if !strings.Contains(*target, c.old) {
				t.Fatalf("the fixture no longer contains %q; update the mutation", c.old)
			}
			*target = strings.Replace(*target, c.old, c.new, 1)
			problems := judgeHardening(mutated)
			if !strings.Contains(strings.Join(problems, "\n"), c.want) {
				t.Fatalf("mutation not refused (want a problem naming %q): %v", c.want, problems)
			}
		})
	}
}
