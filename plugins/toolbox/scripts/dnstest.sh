#!/bin/sh
# Tests DNS servers from the server: asks each of SERVERS (separated by
# spaces) for the A record of Q, two seconds at most, with dig, python3,
# nslookup or host, whichever is there first. One line a server:
# r<TAB>server<TAB>milliseconds<TAB>address<TAB>error, the address empty
# when it failed. SYSTEM=1 tests the system's own resolver too: a line
# s<TAB><TAB>milliseconds<TAB>address<TAB>error.

now() {
  t=$(date +%s%N 2>/dev/null)
  case $t in
  *N | '') echo "" ;;
  *) echo $((t / 1000000)) ;;
  esac
}

since() {
  if [ -n "$1" ] && [ -n "$(now)" ]; then echo $(($(now) - $1)); fi
}

# tmo runs a command for SECONDS at most, where timeout is there.
tmo() {
  if have timeout; then
    timeout "$@"
  else
    shift
    "$@"
  fi
}

viadig() {
  out=$(dig "@$1" "$2" A +time=2 +tries=1 +noall +answer +stats 2>&1)
  ans=$(printf '%s\n' "$out" | awk '$4 == "A" { print $5; exit }')
  ms=$(printf '%s\n' "$out" | awk '/Query time:/ { print $4; exit }')
  err=""
  if [ -z "$ans" ]; then
    err=$(printf '%s\n' "$out" | grep -iE 'timed out|refused|unreachable|error|failed' | head -n 1 | sed 's/^;; *//')
    [ -n "$err" ] || err="no answer"
  fi
}

viapython() {
  out=$(python3 - "$1" "$2" 2>&1 <<'PY'
import random, socket, struct, sys, time
server, name = sys.argv[1], sys.argv[2]
q = struct.pack(">HHHHHH", random.randint(0, 65535), 0x0100, 1, 0, 0, 0)
q += b"".join(bytes([len(p)]) + p.encode() for p in name.rstrip(".").split(".")) + b"\0" + struct.pack(">HH", 1, 1)
try:
    info = socket.getaddrinfo(server, 53, 0, socket.SOCK_DGRAM)[0]
    s = socket.socket(info[0], socket.SOCK_DGRAM)
    s.settimeout(2)
    t = time.time()
    s.sendto(q, info[4])
    data = s.recv(4096)
    ms = int((time.time() - t) * 1000)
except socket.timeout:
    print("\t\ttimed out")
    sys.exit(0)
except OSError as e:
    print("\t\t" + (e.strerror or str(e)))
    sys.exit(0)

def skip(off):
    while True:
        n = data[off]
        if n == 0:
            return off + 1
        if n & 0xC0 == 0xC0:
            return off + 2
        off += n + 1

rcode = data[3] & 15
if rcode:
    print("%d\t\tanswer code %d" % (ms, rcode))
    sys.exit(0)
count = struct.unpack(">H", data[6:8])[0]
off = skip(12) + 4
for _ in range(count):
    off = skip(off)
    kind, _, _, size = struct.unpack(">HHIH", data[off:off + 10])
    off += 10
    if kind == 1 and size == 4:
        print("%d\t%s\t" % (ms, socket.inet_ntoa(data[off:off + 4])))
        sys.exit(0)
    off += size
print("%d\t\tno answer" % ms)
PY
)
  ms=$(printf '%s' "$out" | awk -F '\t' '{ print $1 }')
  ans=$(printf '%s' "$out" | awk -F '\t' '{ print $2 }')
  err=$(printf '%s' "$out" | awk -F '\t' 'NF > 2 { print $3 } NF < 3 { print }' | head -n 1)
}

viaother() {
  t0=$(now)
  if have nslookup; then
    out=$(tmo 4 nslookup "$2" "$1" 2>&1)
    ans=$(printf '%s\n' "$out" | awk '/^Name:/ { name = 1; next } name && /^Address/ { sub(/^Address[^:]*: */, ""); print; exit }')
  else
    out=$(tmo 4 host -W 2 -t A "$2" "$1" 2>&1)
    ans=$(printf '%s\n' "$out" | awk '/has address/ { print $NF; exit }')
  fi
  ms=$(since "$t0")
  err=""
  if [ -z "$ans" ]; then
    err=$(printf '%s\n' "$out" | grep -iE 'timed out|refused|unreachable|error|NXDOMAIN|not found' | head -n 1 | sed 's/^;; *//')
    [ -n "$err" ] || err="no answer"
  fi
}

tool=""
for t in dig python3 nslookup host; do
  if have "$t"; then
    tool=$t
    break
  fi
done
[ -n "$tool" ] || die 3 "no dig, python3, nslookup or host to test DNS with"
echo "tool $tool"
for s in $SERVERS; do
  case $tool in
  dig) viadig "$s" "$Q" ;;
  python3) viapython "$s" "$Q" ;;
  *) viaother "$s" "$Q" ;;
  esac
  printf 'r\t%s\t%s\t%s\t%s\n' "$s" "$ms" "$ans" "$err"
done
if [ "$SYSTEM" = 1 ]; then
  t0=$(now)
  ans=$(getent ahostsv4 "$Q" 2>/dev/null | awk '{ print $1; exit }')
  printf 's\t\t%s\t%s\t%s\n' "$(since "$t0")" "$ans" "$([ -n "$ans" ] || echo "the system cannot resolve $Q")"
fi
exit 0
