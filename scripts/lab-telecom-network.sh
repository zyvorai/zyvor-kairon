#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Network behaviour drill for telecom qualification (phase 7 of
# docs/telecom-qualification.md). On --node it creates guests on --bridge
# (tap networking, eBPF edge), runs commands inside them and checks:
#
#   forwarding-guest
#       A guest routes between its NIC and a namespace behind it, so frames
#       leave it with a source address that is not its own. Forwarding must
#       work with spec.network.antiSpoof off (the default) and be dropped
#       with reason spoof_ip with it on, while the guest itself stays
#       reachable.
#   sctp
#       An SCTP association between two guests; a MachineNetworkPolicy rule
#       sctp/PORT lets it through and one that lists only tcp/PORT blocks it.
#       Multi-homing is not exercised.
#   ipv6
#       Both guests get an IPv6 address next to IPv4; ping6 works, a policy
#       with an IPv6 allowCidrs passes it and one with another prefix blocks
#       it, and `kaironctl network flows` lists the IPv6 flow.
#   vlan-qinq
#       An 802.1Q tagged and an 802.1ad + 802.1Q double-tagged ping pass.
#   jumbo
#       A 9000-byte MTU on both guests carries an unfragmented 8972-byte
#       ping.
#   multicast
#       A multicast group joined in one guest receives what the other sends,
#       in both directions.
#   multi-nic
#       Two guests with a second NIC each on --bridge-b talk over it; a
#       policy that denies that network blocks it and leaves the first NIC
#       working (policy is per Machine, so this shows whether the extra NIC
#       is covered). Needs --bridge-b.
#   policy-overhead
#       iperf3 throughput and ping latency between two guests, with and
#       without a MachineNetworkPolicy on the client; passes when the policy
#       costs no more than KAIRON_NET_MAX_OVERHEAD_PCT (default 20) percent.
#
# and prints COMPATIBILITY.md rows. A case that cannot be exercised is
# reported "not run" with the reason: no way into the guests (set
# --guest-ssh-user and --guest-ssh-key, or KAIRON_UI_URL and KAIRON_UI_TOKEN
# with spec.guestAgent), a tool missing in the guest (ip, ping, ncat with
# --sctp, iperf3, python3), or no usable host bridge. The Machines and
# policies it creates are deleted on exit.
#
# Usage:
#   lab-telecom-network.sh --node=NAME --image=PATH --bridge=NAME
#       [--bridge-b=NAME] [--guest-ssh-user=USER --guest-ssh-key=FILE
#       [--guest-ssh-jump=USER@HOST]] [--node-ssh=USER@HOST]
#       [--namespace=ns] [--timeout=600]
#
# --guest-ssh-* reach a guest by its IP with ssh (the key's public half is
# added through cloud-init; the user needs passwordless sudo, or be root).
# Without them the guests are reached through kairon-ui and the guest agent
# (lib/lab.sh guest_exec). --node-ssh lets the drill check that the host
# bridge exists and read its MTU. Needs KAIRON_KUBE_* (lib/lab.sh).
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
NODE=""; IMAGE=""; BRIDGE=""; BRIDGE_B=""; TIMEOUT=600
GUSER="${KAIRON_LAB_GUEST_SSH_USER:-}"; GKEY="${KAIRON_LAB_GUEST_SSH_KEY:-}"; GJUMP=""
NODE_SSH="${KAIRON_HW_SOURCE_SSH:-}"
MAX_OVERHEAD="${KAIRON_NET_MAX_OVERHEAD_PCT:-20}"
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --bridge=*) BRIDGE="${arg#*=}" ;;
    --bridge-b=*) BRIDGE_B="${arg#*=}" ;;
    --guest-ssh-user=*) GUSER="${arg#*=}" ;;
    --guest-ssh-key=*) GKEY="${arg#*=}" ;;
    --guest-ssh-jump=*) GJUMP="${arg#*=}" ;;
    --node-ssh=*) NODE_SSH="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" && -n "$BRIDGE" ]] || { echo "usage: $0 --node=NAME --image=PATH --bridge=NAME [--bridge-b=NAME] [--guest-ssh-user=U --guest-ssh-key=FILE] [--node-ssh=USER@HOST]" >&2; exit 1; }

STAMP="$(date -u +%m%d%H%M%S)"
CASES=(forwarding-guest sctp ipv6 vlan-qinq jumbo multicast multi-nic policy-overhead)
CREATED=(); POLICIES=()
EMPTY='{}'
declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

# Pure-logic helpers: parsing guest output and building request bodies.
netpy() {
  python3 -I -c "$(cat <<'PYEOF'
import json, re, sys
cmd, args = sys.argv[1], sys.argv[2:]
KNOWN = ["spoof_ip", "spoof_mac", "dns_deny", "sni_deny", "rate_limit", "policy_deny", "default_deny", "malformed", "migration"]
if cmd == "execres":
    # guest_exec JSON -> stdout, exit status of the guest command
    r = json.load(sys.stdin)
    sys.stdout.write(r.get("stdout") or "")
    sys.exit(int(r["exitCode"]) & 255 if "exitCode" in r else 255)
elif cmd == "iperf":
    # iperf3 -J output -> Mbit/s received
    j = json.load(sys.stdin)
    if j.get("error"):
        sys.exit(j["error"])
    print("%.1f" % (j["end"]["sum_received"]["bits_per_second"] / 1e6))
elif cmd == "rtt":
    # ping summary -> "AVG_MS LOSS_PCT"
    t = sys.stdin.read()
    m = re.search(r"= ([\d.]+)/([\d.]+)/([\d.]+)", t)
    l = re.search(r"([\d.]+)% packet loss", t)
    if not m or not l:
        sys.exit("no ping summary")
    print(m.group(2), l.group(1))
elif cmd == "mean":
    v = [float(a) for a in args]
    print("%.1f" % (sum(v) / len(v)))
elif cmd == "overhead":
    # overhead BASE WITH -> percent throughput lost (negative: gained)
    b, w = float(args[0]), float(args[1])
    if b <= 0:
        sys.exit("baseline throughput is zero")
    print("%.1f" % ((b - w) / b * 100))
elif cmd == "reasons":
    # drop listing text -> known reasons present, comma separated
    t = sys.stdin.read()
    print(",".join(r for r in KNOWN if r in t))
elif cmd == "machine":
    name, node, image, bridge, extra, user, pub = args
    net = {"mode": "tap", "bridge": bridge, "dataplaneMode": "ebpf"}
    net.update(json.loads(extra))
    spec = {"image": {"path": image}, "resources": {"cpu": "1", "memory": "512Mi"},
            "runtime": {"backend": "qemu"}, "network": net,
            "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
            "guestAgent": {"enabled": True}, "powerState": "Running"}
    if pub:
        ci = {"sshAuthorizedKeys": [pub]}
        if user:
            ci["user"] = user
        spec["cloudInit"] = ci
    print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                      "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-network"}}, "spec": spec}))
elif cmd == "policy":
    name, machine, default_allow, cidrs, deny, ports, icmp = args
    pol = {"defaultAllow": default_allow == "true", "allowIcmp": icmp == "true"}
    for key, val in (("allowCidrs", cidrs), ("denyCidrs", deny), ("allowPorts", ports)):
        if val:
            pol[key] = val.split(",")
    print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "MachineNetworkPolicy",
                      "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-network"}},
                      "spec": {"machineName": machine, "policy": pol}}))
else:
    sys.exit("unknown command " + cmd)
PYEOF
)" "$@"
}

# --- Machines and policies ---------------------------------------------------
PUBKEY=""
if [[ -n "$GKEY" && -r "$GKEY" ]]; then PUBKEY="$(ssh-keygen -y -f "$GKEY" 2>/dev/null || true)"; fi

# make_machine NAME [EXTRA_NETWORK_JSON]
make_machine() {
  local body
  body="$(netpy machine "$1" "$NODE" "$IMAGE" "$BRIDGE" "${2:-$EMPTY}" "$GUSER" "$PUBKEY")"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$1")
}
machine_gone() { local rc=0; kube_exists "$(machine_path "$NAMESPACE" "$1")" || rc=$?; [[ $rc == 1 ]]; }
delete_machine() {
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true
  wait_until 300 "$1 deleted" machine_gone "$1" || true
}
policy_path() { echo "$LAB_API/namespaces/$NAMESPACE/machinenetworkpolicies/$1"; }
delete_policy() { kube_curl DELETE "$(policy_path "$1")" >/dev/null 2>&1 || true; }
# set_policy NAME MACHINE DEFAULT_ALLOW ALLOW_CIDRS DENY_CIDRS PORTS ICMP
# (lists comma separated). Replaces a policy of that name.
set_policy() {
  delete_policy "$1"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machinenetworkpolicies" "$(netpy policy "$@")" >/dev/null
  POLICIES+=("$1")
}
status_message() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true; }
guest_ip() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("guestIP") or ""' 2>/dev/null || true; }

cleanup() {
  local x
  for x in ${POLICIES[@]+"${POLICIES[@]}"}; do delete_policy "$x"; done
  for x in ${CREATED[@]+"${CREATED[@]}"}; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$x")" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT
# case_cleanup -- end of a case: its policies and Machines go now.
case_cleanup() {
  local x
  for x in ${POLICIES[@]+"${POLICIES[@]}"}; do delete_policy "$x"; done
  for x in ${CREATED[@]+"${CREATED[@]}"}; do delete_machine "$x"; done
  POLICIES=(); CREATED=()
}

# --- the way into a guest ----------------------------------------------------
GMODE=none
if [[ -n "$GUSER" && -n "$GKEY" ]]; then
  if [[ -r "$GKEY" ]]; then GMODE=ssh; fi
elif [[ -n "${KAIRON_UI_URL:-}" && -n "${KAIRON_UI_TOKEN:-}" ]]; then
  GMODE=ui
fi
why_no_guest() {
  if [[ -n "$GUSER$GKEY" ]]; then echo "--guest-ssh-user and a readable --guest-ssh-key are both needed"
  else echo "no way into a guest: set --guest-ssh-user and --guest-ssh-key, or KAIRON_UI_URL and KAIRON_UI_TOKEN (with spec.guestAgent)"; fi
}

# gx MACHINE SCRIPT [TIMEOUT] -- runs SCRIPT as root in the guest through
# /bin/sh; prints its stdout and returns its exit status. Background jobs in
# SCRIPT must redirect their output or the call never returns.
gx() {
  local m="$1" script="$2" t="${3:-60}" ip out rc=0
  case "$GMODE" in
    ssh)
      ip="$(guest_ip "$m")"; [[ -n "$ip" ]] || return 255
      printf '%s\n' "$script" | timeout "$t" ssh -o BatchMode=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
        -i "$GKEY" ${GJUMP:+-J "$GJUMP"} "$GUSER@$ip" 'if [ "$(id -u)" = 0 ]; then sh -s; else sudo -n sh -s; fi' || rc=$?
      return "$rc" ;;
    ui)
      out="$(guest_exec "$NAMESPACE" "$m" "$script" "$t" 2>/dev/null)" || return 255
      netpy execres <<< "$out" || rc=$?
      return "$rc" ;;
    *) return 255 ;;
  esac
}
# have_tools CASE MACHINE TOOL... -- "not run" for CASE when a tool is missing.
have_tools() {
  local c="$1" m="$2" miss; shift 2
  miss="$(gx "$m" "for t in $*; do command -v \$t >/dev/null 2>&1 || echo \$t; done" 2>/dev/null | tr '\n' ' ')" || miss="(could not run commands in $m)"
  if [[ -n "${miss// /}" ]]; then result "$c" "not run" "guest $m lacks: ${miss% }"; return 1; fi
}
# ifsnip IP -- shell text that sets IF to the guest interface holding IP.
ifsnip() { echo "IF=\$(ip -o -4 addr show | awk 'index(\$4,\"$1/\")==1{print \$2; exit}'); "; }
# ifmac MAC -- the same, for the interface with MAC (sets IF2).
ifmac() { echo "IF2=\$(ip -o link | awk 'tolower(\$0) ~ /link\\/ether $1/ {sub(/:\$/,\"\",\$2); print \$2; exit}'); "; }

# edge_reasons MACHINE -- drop reasons the edge recorded; returns 2 when
# kaironctl cannot read them (no KAIRON_UI_URL, or the edge is off).
edge_reasons() {
  local out
  out="$("$KAIRONCTL" network drops "$1" --namespace "$NAMESPACE" --limit 100 2>&1)" || return 2
  netpy reasons <<< "$out"
}
drops_note() { local r; r="$(edge_reasons "$1" 2>/dev/null || true)"; if [[ -n "$r" ]]; then echo "edge drops: $r"; else echo "no drops attributed"; fi; }
# flows_have MACHINE TEXT -- 0 listed, 1 not listed, 2 flows unavailable.
flows_have() {
  local out
  out="$("$KAIRONCTL" network flows "$1" --namespace "$NAMESPACE" --limit 200 2>&1)" || return 2
  grep -qF -- "$2" <<< "$out"
}

# bring_up CASE MACHINE... -- Machines healthy and reachable, else sets the
# case's result and returns 1.
bring_up() {
  local c="$1" m; shift
  for m in "$@"; do
    if ! wait_until "$TIMEOUT" "$m Running with a guest IP" machine_healthy "$NAMESPACE" "$m" "$NODE"; then
      result "$c" fail "$m never became healthy on bridge $BRIDGE: $(status_message "$m")"; return 1
    fi
  done
  for m in "$@"; do
    if ! wait_until 240 "a command in $m" gx "$m" true 20; then
      result "$c" "not run" "cannot run commands in $m ($GMODE); is the guest agent or sshd up, and the user able to sudo?"; return 1
    fi
  done
}
# pair CASE A B [NETJSON_A [NETJSON_B]] -- two Machines, up.
pair() {
  make_machine "$2" "${4:-$EMPTY}"; make_machine "$3" "${5:-$EMPTY}"
  bring_up "$1" "$2" "$3"
}
ping_ok() { gx "$1" "ping -c 3 -W 2 $2 >/dev/null 2>&1" 40 >/dev/null; }
ping6_ok() { gx "$1" "ping6 -c 3 -W 2 $2 >/dev/null 2>&1 || ping -6 -c 3 -W 2 $2 >/dev/null 2>&1" 40 >/dev/null; }
# blocked CMD... -- the check keeps failing 12s after the setting changed.
blocked() { sleep 12; ! "$@"; }

# --- preconditions -----------------------------------------------------------
GLOBAL_WHY=""
if [[ "$GMODE" == none ]]; then GLOBAL_WHY="$(why_no_guest)"; fi
if [[ -z "$GLOBAL_WHY" && -n "$NODE_SSH" ]]; then
  if ! lab_ssh "$NODE_SSH" "ip link show '$BRIDGE'" >/dev/null 2>&1; then GLOBAL_WHY="host bridge $BRIDGE not found on $NODE (checked over --node-ssh)"; fi
fi
bridge_mtu() { lab_ssh "$NODE_SSH" "cat /sys/class/net/'$BRIDGE'/mtu" 2>/dev/null || true; }

# --- forwarding-guest --------------------------------------------------------
case_forwarding() {
  local c=forwarding-guest R="tnet-fwd-r-$STAMP" C="tnet-fwd-c-$STAMP" mode extra rip cip reasons
  for mode in off on; do
    extra="$EMPTY"; [[ "$mode" == on ]] && extra='{"antiSpoof":true,"learnIP":true,"dataplaneRequired":true}'
    if [[ "$mode" == off ]]; then
      make_machine "$C"; make_machine "$R" "$extra"
    else
      delete_machine "$R"; make_machine "$R" "$extra"
    fi
    bring_up "$c" "$C" "$R" || return 0
    if [[ "$mode" == off ]]; then have_tools "$c" "$R" ip sysctl ping || return 0; have_tools "$c" "$C" ip ping || return 0; fi
    rip="$(guest_ip "$R")"; cip="$(guest_ip "$C")"
    # R forwards between its NIC and a namespace that owns 198.18.77.1.
    if ! gx "$R" "sysctl -w net.ipv4.ip_forward=1 >/dev/null; ip netns del kbehind 2>/dev/null; ip netns add kbehind && ip link add kv0 type veth peer name kv1 && ip link set kv1 netns kbehind && ip addr add 198.18.77.254/24 dev kv0 && ip link set kv0 up && ip netns exec kbehind sh -c 'ip link set lo up; ip addr add 198.18.77.1/24 dev kv1; ip link set kv1 up; ip route add default via 198.18.77.254'" 60 >/dev/null; then
      result "$c" "not run" "could not build a namespace behind $R (ip netns or veth unavailable in the guest)"; return 0
    fi
    gx "$C" "ip route replace 198.18.77.0/24 via $rip" >/dev/null
    if [[ "$mode" == off ]]; then
      if ! wait_until 30 "forwarding with antiSpoof off" ping_ok "$C" 198.18.77.1; then
        result "$c" fail "with antiSpoof off, $R did not forward for an address that is not its own ($cip -> 198.18.77.1 via $rip): $(drops_note "$R")"; return 0
      fi
    else
      if ! ping_ok "$C" "$rip"; then result "$c" fail "with antiSpoof on, $R ($rip) itself became unreachable from $C ($cip): $(drops_note "$R")"; return 0; fi
      if ! blocked ping_ok "$C" 198.18.77.1; then
        result "$c" fail "with antiSpoof on, frames from $R with source 198.18.77.1 were still forwarded (docs: dropped as spoof_ip)"; return 0
      fi
      reasons=""
      for _ in 1 2 3 4 5 6; do
        reasons="$(edge_reasons "$R" 2>/dev/null)" || { reasons="?"; break; }
        [[ "$reasons" == *spoof_ip* ]] && break
        sleep 5
      done
      if [[ "$reasons" == "?" ]]; then
        result "$c" "not run" "forwarding works with antiSpoof off and is blocked with it on, but the drop reason could not be read (needs KAIRON_UI_URL for kaironctl network drops)"
      elif [[ "$reasons" != *spoof_ip* ]]; then
        result "$c" fail "forwarding blocked with antiSpoof on, but not attributed to spoof_ip (reasons: ${reasons:-none})"
      else
        result "$c" pass "antiSpoof off: $R forwarded for 198.18.77.1; on: dropped as spoof_ip while $R stayed reachable"
      fi
    fi
  done
}

# --- sctp --------------------------------------------------------------------
# sctp_try SRC DST DSTIP -- one association: DST listens, SRC sends a token.
sctp_try() {
  local tok="k$RANDOM$RANDOM"
  gx "$2" "pkill ncat 2>/dev/null; rm -f /tmp/k.sctp; nohup timeout 25 ncat --sctp -l -p 7777 >/tmp/k.sctp 2>/dev/null </dev/null & sleep 1; true" 20 >/dev/null
  gx "$1" "echo $tok | timeout 8 ncat --sctp $3 7777 >/dev/null 2>&1; true" 20 >/dev/null
  sleep 1
  gx "$2" "grep -q $tok /tmp/k.sctp" 20 >/dev/null
}
case_sctp() {
  local c=sctp A="tnet-sctp-a-$STAMP" B="tnet-sctp-b-$STAMP" bip probe='modprobe sctp 2>/dev/null; ncat --help 2>&1 | grep -q -- --sctp'
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" ncat ip || return 0; have_tools "$c" "$B" ncat || return 0
  if ! gx "$A" "$probe" >/dev/null || ! gx "$B" "$probe" >/dev/null; then
    result "$c" "not run" "ncat in the guests has no --sctp support"; return 0
  fi
  bip="$(guest_ip "$B")"
  if ! sctp_try "$A" "$B" "$bip"; then result "$c" fail "no SCTP association from $A to $B ($bip:7777) with no policy: $(drops_note "$A")"; return 0; fi
  set_policy tnet-sctp-allow "$A" false "$bip/32" "" sctp/7777 true
  if ! wait_until 60 "SCTP allowed by policy" sctp_try "$A" "$B" "$bip"; then
    result "$c" fail "policy allowPorts sctp/7777 did not let the association through: $(drops_note "$A")"; return 0
  fi
  set_policy tnet-sctp-tcponly "$A" false "$bip/32" "" tcp/7777 true
  if ! blocked sctp_try "$A" "$B" "$bip"; then result "$c" fail "a policy allowing only tcp/7777 still let SCTP through"; return 0; fi
  result "$c" pass "SCTP association $A -> $B; allowed by sctp/7777, blocked by a tcp/7777-only policy ($(drops_note "$A")); multi-homing not exercised"
}

# --- ipv6 --------------------------------------------------------------------
case_ipv6() {
  local c=ipv6 A="tnet-v6-a-$STAMP" B="tnet-v6-b-$STAMP" aip bip fl r
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" ip ping || return 0; have_tools "$c" "$B" ip ping || return 0
  aip="$(guest_ip "$A")"; bip="$(guest_ip "$B")"
  gx "$A" "$(ifsnip "$aip")"'ip -6 addr add fd00:6b:1::1/64 dev $IF nodad' >/dev/null || { result "$c" "not run" "guest $A cannot take an IPv6 address"; return 0; }
  gx "$B" "$(ifsnip "$bip")"'ip -6 addr add fd00:6b:1::2/64 dev $IF nodad' >/dev/null || { result "$c" "not run" "guest $B cannot take an IPv6 address"; return 0; }
  ping_ok "$A" "$bip" || { result "$c" fail "IPv4 between the dual-stack guests failed"; return 0; }
  wait_until 30 "ping6 $A -> $B" ping6_ok "$A" fd00:6b:1::2 || { result "$c" fail "ping6 fd00:6b:1::2 from $A failed: $(drops_note "$A")"; return 0; }
  set_policy tnet-v6-allow "$A" false "fd00:6b:1::/64" "" "" true
  wait_until 60 "ping6 allowed by policy" ping6_ok "$A" fd00:6b:1::2 || { result "$c" fail "a policy with allowCidrs fd00:6b:1::/64 blocked ping6: $(drops_note "$A")"; return 0; }
  r=0; flows_have "$A" fd00:6b:1 || r=$?
  case "$r" in 0) fl="the IPv6 flow is listed" ;; 1) fl="the IPv6 flow is not listed" ;; *) fl="flows unavailable" ;; esac
  set_policy tnet-v6-other "$A" false "fd00:6b:2::/64" "" "" true
  if ! blocked ping6_ok "$A" fd00:6b:1::2; then result "$c" fail "a policy allowing only fd00:6b:2::/64 still passed ping6 to fd00:6b:1::2"; return 0; fi
  case "$r" in
    1) result "$c" fail "ping6 and IPv6 policy work but the flow is not in kaironctl network flows" ;;
    2) result "$c" "not run" "dual-stack, ping6 and IPv6 policy work; flows could not be read (needs KAIRON_UI_URL for kaironctl network flows)" ;;
    *) result "$c" pass "dual-stack guests; ping6 passes, allowed by fd00:6b:1::/64, blocked by another prefix; $fl" ;;
  esac
}

# --- vlan-qinq ---------------------------------------------------------------
case_vlan() {
  local c=vlan-qinq A="tnet-vlan-a-$STAMP" B="tnet-vlan-b-$STAMP" n=1 side ip8 s=""
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" ip ping || return 0; have_tools "$c" "$B" ip ping || return 0
  for side in "$A" "$B"; do
    ip8="$(guest_ip "$side")"
    gx "$side" "$(ifsnip "$ip8")"'ip link add link $IF name kv100 type vlan id 100 && ip addr add 198.18.100.'"$n"'/24 dev kv100 && ip link set kv100 up' >/dev/null || { result "$c" "not run" "guest $side cannot create an 802.1Q VLAN interface"; return 0; }
    gx "$side" "$(ifsnip "$ip8")"'ip link add link $IF name kq200 type vlan proto 802.1ad id 200 && ip link set kq200 up && ip link add link kq200 name kq200.300 type vlan proto 802.1q id 300 && ip addr add 198.18.200.'"$n"'/24 dev kq200.300 && ip link set kq200.300 up' >/dev/null || { result "$c" "not run" "guest $side cannot create an 802.1ad (QinQ) interface"; return 0; }
    n=$((n + 1))
  done
  wait_until 30 "tagged ping" ping_ok "$A" 198.18.100.2 || s+="802.1Q tagged ping failed; "
  wait_until 30 "double-tagged ping" ping_ok "$A" 198.18.200.2 || s+="802.1ad+802.1Q double-tagged ping failed; "
  if [[ -n "$s" ]]; then result "$c" fail "${s}$(drops_note "$A")"; else result "$c" pass "tagged (VLAN 100) and double-tagged (S-VLAN 200, C-VLAN 300) pings between $A and $B passed"; fi
}

# --- jumbo -------------------------------------------------------------------
case_jumbo() {
  local c=jumbo A="tnet-mtu-a-$STAMP" B="tnet-mtu-b-$STAMP" bip hm="not checked" side ip8 m
  if [[ -n "$NODE_SSH" ]]; then
    m="$(bridge_mtu)"
    if [[ -n "$m" ]]; then
      hm="$m"
      if (( m < 9000 )); then result "$c" "not run" "host bridge $BRIDGE has MTU $m; it needs 9000 (and so do the taps and any uplink)"; return 0; fi
    fi
  fi
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" ip ping || return 0; have_tools "$c" "$B" ip ping || return 0
  bip="$(guest_ip "$B")"
  ping_ok "$A" "$bip" || { result "$c" fail "$A cannot ping $B at the default MTU"; return 0; }
  for side in "$A" "$B"; do
    ip8="$(guest_ip "$side")"
    gx "$side" "$(ifsnip "$ip8")"'ip link set dev $IF mtu 9000' >/dev/null || { result "$c" fail "the guest NIC of $side refused MTU 9000"; return 0; }
  done
  if wait_until 30 "8972-byte unfragmented ping" gx "$A" "ping -M do -s 8972 -c 3 -W 2 $bip >/dev/null 2>&1" 40; then
    result "$c" pass "8972-byte unfragmented ping $A -> $B at MTU 9000 (host bridge MTU $hm)"
  else
    m="even a 1500-byte one fails"; gx "$A" "ping -M do -s 1472 -c 2 -W 2 $bip >/dev/null 2>&1" 20 >/dev/null && m="a 1500-byte one passes"
    result "$c" fail "MTU 9000 set in both guests but an 8972-byte DF ping failed ($m); host bridge MTU $hm; $(drops_note "$A")"
  fi
}

# --- multicast ---------------------------------------------------------------
# Joins GROUP:PORT on IFADDR and reports what arrives, or sends a token to it.
MC_PY='import socket, sys, time
mode, group, port, ifaddr, tok = sys.argv[1:6]
port = int(port)
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
if mode == "recv":
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("", port))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, socket.inet_aton(group) + socket.inet_aton(ifaddr))
    s.settimeout(12)
    try:
        while tok.encode() not in s.recvfrom(1500)[0]:
            pass
        print("got")
    except socket.timeout:
        sys.exit(1)
else:
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(ifaddr))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 2)
    for _ in range(6):
        s.sendto(tok.encode(), (group, port))
        time.sleep(1)'
# mc_try SRC DST -- DST joins 239.77.77.77, SRC sends to it.
mc_try() {
  local tok="k$RANDOM$RANDOM" dip sip
  dip="$(guest_ip "$2")"; sip="$(guest_ip "$1")"
  gx "$2" "cat >/tmp/kmc.py <<'EOF'
$MC_PY
EOF
rm -f /tmp/kmc.out; nohup python3 /tmp/kmc.py recv 239.77.77.77 7788 $dip $tok >/tmp/kmc.out 2>&1 </dev/null & sleep 2; true" 30 >/dev/null
  gx "$1" "cat >/tmp/kmc.py <<'EOF'
$MC_PY
EOF
python3 /tmp/kmc.py send 239.77.77.77 7788 $sip $tok" 30 >/dev/null || true
  sleep 1
  gx "$2" 'grep -q got /tmp/kmc.out' 20 >/dev/null
}
case_multicast() {
  local c=multicast A="tnet-mc-a-$STAMP" B="tnet-mc-b-$STAMP" s=""
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" python3 ip || return 0; have_tools "$c" "$B" python3 || return 0
  mc_try "$A" "$B" || s+="$A -> $B not received; "
  mc_try "$B" "$A" || s+="$B -> $A not received; "
  if [[ -n "$s" ]]; then result "$c" fail "${s}group 239.77.77.77: $(drops_note "$A") / $(drops_note "$B")"; else result "$c" pass "group 239.77.77.77 joined in one guest received what the other sent, both directions"; fi
}

# --- multi-nic ---------------------------------------------------------------
case_multinic() {
  local c=multi-nic A="tnet-nic-a-$STAMP" B="tnet-nic-b-$STAMP" bip s="" n=1 side mac
  if [[ -z "$BRIDGE_B" ]]; then result "$c" "not run" "needs --bridge-b NAME: a second host bridge, so the NICs sit on different networks"; return 0; fi
  pair "$c" "$A" "$B" \
    "{\"extraInterfaces\":[{\"name\":\"nic1\",\"bridge\":\"$BRIDGE_B\",\"mac\":\"02:00:00:00:50:01\"}]}" \
    "{\"extraInterfaces\":[{\"name\":\"nic1\",\"bridge\":\"$BRIDGE_B\",\"mac\":\"02:00:00:00:50:02\"}]}" || return 0
  have_tools "$c" "$A" ip ping || return 0; have_tools "$c" "$B" ip ping || return 0
  bip="$(guest_ip "$B")"
  for side in "$A" "$B"; do
    mac="02:00:00:00:50:0$n"
    if ! wait_until 90 "the second NIC in $side" gx "$side" "$(ifmac "$mac")"'[ -n "$IF2" ]' 20; then
      result "$c" fail "the extra NIC ($mac on $BRIDGE_B) never appeared in $side"; return 0
    fi
    gx "$side" "$(ifmac "$mac")"'ip addr add 198.18.50.'"$n"'/24 dev $IF2 && ip link set $IF2 up' >/dev/null || { result "$c" fail "could not address the extra NIC in $side"; return 0; }
    n=$((n + 1))
  done
  nic2_ping() { gx "$A" "$(ifmac 02:00:00:00:50:01)"'ping -c 3 -W 2 -I $IF2 198.18.50.2 >/dev/null 2>&1' 40 >/dev/null; }
  ping_ok "$A" "$bip" || s+="first network (bridge $BRIDGE) ping failed; "
  wait_until 30 "ping over the second network" nic2_ping || s+="second network (bridge $BRIDGE_B) ping failed; "
  if [[ -n "$s" ]]; then result "$c" fail "${s}$(drops_note "$A")"; return 0; fi
  set_policy tnet-nic-deny2 "$A" true "" 198.18.50.0/24 "" true
  if ! blocked nic2_ping; then
    result "$c" fail "both NICs carry traffic on separate networks, but a policy denying 198.18.50.0/24 did not block the extra NIC (policy is per Machine and may cover only the primary tap)"; return 0
  fi
  if ! ping_ok "$A" "$bip"; then result "$c" fail "the policy denying 198.18.50.0/24 also broke the first NIC"; return 0; fi
  result "$c" pass "NICs on $BRIDGE and $BRIDGE_B both carry traffic; a policy denying the second network blocked it and left the first working"
}

# --- policy-overhead ---------------------------------------------------------
# run_iperf CLIENT SERVERIP -- Mbit/s received over 8s.
run_iperf() { local out; out="$(gx "$1" "iperf3 -c $2 -t 8 -J" 60 2>/dev/null)" || return 1; netpy iperf <<< "$out"; }
# run_lat CLIENT SERVERIP -- "AVG_MS LOSS_PCT".
run_lat() { local out; out="$(gx "$1" "ping -c 20 -i 0.2 -q $2" 40 2>/dev/null)" || return 1; netpy rtt <<< "$out"; }
case_overhead() {
  local c=policy-overhead A="tnet-pol-a-$STAMP" B="tnet-pol-b-$STAMP" bip b1 b2 pol lat0 lat1 mean ov note
  pair "$c" "$A" "$B" || return 0
  have_tools "$c" "$A" iperf3 ping || return 0; have_tools "$c" "$B" iperf3 || return 0
  bip="$(guest_ip "$B")"
  gx "$B" 'pkill iperf3 2>/dev/null; nohup iperf3 -s >/dev/null 2>&1 </dev/null & sleep 1; true' 20 >/dev/null
  b1="$(run_iperf "$A" "$bip")" || { result "$c" fail "iperf3 $A -> $B failed with no policy"; return 0; }
  lat0="$(run_lat "$A" "$bip")" || lat0="? ?"
  set_policy tnet-pol-allow "$A" false "$bip/32" "" tcp/5201 true
  sleep 12
  pol="$(run_iperf "$A" "$bip")" || { result "$c" fail "iperf3 $A -> $B failed with an allow policy on $A: $(drops_note "$A")"; return 0; }
  lat1="$(run_lat "$A" "$bip")" || lat1="? ?"
  delete_policy tnet-pol-allow; sleep 12
  b2="$(run_iperf "$A" "$bip")" || { result "$c" fail "iperf3 failed after the policy was removed"; return 0; }
  mean="$(netpy mean "$b1" "$b2")"
  ov="$(netpy overhead "$mean" "$pol")" || { result "$c" fail "no baseline throughput"; return 0; }
  note="no policy $b1 and $b2 Mbit/s (mean $mean), policy $pol Mbit/s, overhead ${ov}%; ping avg ms and loss % no policy [$lat0], policy [$lat1]"
  if awk -v o="$ov" -v m="$MAX_OVERHEAD" 'BEGIN{exit !(o > m)}'; then
    result "$c" fail "policy costs more than ${MAX_OVERHEAD}%: $note"
  else
    result "$c" pass "$note (limit ${MAX_OVERHEAD}%, virtio tap NIC)"
  fi
}

# --- run ---------------------------------------------------------------------
# run_case NAME FUNCTION -- a case that returns with no result is a failure.
run_case() {
  if [[ -n "$GLOBAL_WHY" ]]; then result "$1" "not run" "$GLOBAL_WHY"; return 0; fi
  "$2" || true
  [[ -n "${RESULT[$1]:-}" ]] || result "$1" fail "the case ended without a result"
  case_cleanup
}
run_case forwarding-guest case_forwarding
run_case sctp case_sctp
run_case ipv6 case_ipv6
run_case vlan-qinq case_vlan
run_case jumbo case_jumbo
run_case multicast case_multicast
run_case multi-nic case_multinic
run_case policy-overhead case_overhead

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in "${CASES[@]}"; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  echo "| Network: $c | $r | $today | Node $NODE, bridge $BRIDGE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"
