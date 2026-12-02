#!/bin/bash
# Run inside the dedicated credential-free Lima fixture guest as its operator.
set -euo pipefail
root=/var/lib/factory-linux-gateway-fixture
gateway=factory-f22-gateway
peer=factory-f22-peer
launch=factory-f22-origin.service
engine=factory-f22-agentgateway.service

case "${1:-}" in
setup)
    [[ ! -e $root && ! -L $root ]]
    ! ip netns list | awk '{print $1}' | grep -Fx -e "$gateway" -e "$peer"
    ! ip link show dev f22ingress >/dev/null 2>&1
    umask 077
    mkdir -m 0711 "$root"
    tar -xf - -C "$root" <&3
    cd "$root"
    printf '%s\n' 'a797d8d74f7536ba93b3622208e4e868f792f35999c9e1fa7ca4af09fab91e42  agentgateway' | sha256sum --check --status
    chmod 0555 agentgateway
    chmod 0444 issuer.pem route.yaml
    chown nobody:nogroup upstream.token
    chmod 0400 upstream.token
    mkdir -m 0700 bridge
    chown "$2" bridge
    ip netns add "$gateway"
    ip netns add "$peer"
    ip link add f22ingress type veth peer name f22front
    ip link set f22front netns "$gateway"
    ip addr add 198.18.101.1/30 dev f22ingress
    ip link set f22ingress up
    ip -n "$gateway" addr add 198.18.101.2/30 dev f22front
    ip link add f22uplink type veth peer name f22origin
    ip link set f22uplink netns "$gateway"
    ip link set f22origin netns "$peer"
    ip -n "$gateway" addr add 198.18.101.5/30 dev f22uplink
    ip -n "$peer" addr add 198.18.101.6/30 dev f22origin
    ip -n "$gateway" link set f22front up
    ip -n "$gateway" link set f22uplink up
    ip -n "$peer" link set f22origin up
    ip -n "$gateway" link set lo up
    ip -n "$peer" link set lo up
    ip netns exec "$gateway" nft -f - <<'RULES'
table inet factory {
  chain outbound {
    type filter hook output priority 0; policy drop;
    oifname "f22front" ip daddr 198.18.101.1/32 ct state established accept
    oifname "f22uplink" ip daddr 198.18.101.6/32 tcp dport 18443 counter accept
  }
  chain inbound {
    type filter hook input priority 0; policy drop;
    iifname "f22front" ip saddr 198.18.101.1/32 tcp dport 18191 accept
    ct state established,related accept
  }
}
RULES
    systemd-run --quiet --unit "$launch" --property="StandardOutput=append:$root/peer.jsonl" \
        --property="WorkingDirectory=$root" /usr/sbin/ip netns exec "$peer" \
        /usr/bin/python3 -I "$root/origin.py"
    ;;
start)
    cd "$root"
    test -S bridge/authorize.sock
    chown root:nogroup bridge
    chmod 0710 bridge
    chown nobody:nogroup bridge/authorize.sock
    chmod 0600 bridge/authorize.sock
    systemd-run --quiet --unit "$engine" --property="StandardOutput=append:$root/gateway.log" \
        --property="StandardError=append:$root/gateway.log" --property="WorkingDirectory=$root" \
        /usr/sbin/ip netns exec "$gateway" /usr/bin/setpriv --reuid nobody --regid nogroup \
        --clear-groups --no-new-privs --bounding-set=-all /usr/bin/env -i PATH=/usr/bin:/bin \
        "$root/agentgateway" -f "$root/route.yaml"
    for _ in $(seq 1 40); do
        machine=$(ip netns exec "$gateway" ss -H -lnt)
        if [[ $machine == *'198.18.101.2:18191'* ]]; then
            [[ $(printf '%s\n' "$machine" | wc -l) = 1 ]]
            exit 0
        fi
        sleep .05
    done
    exit 1
    ;;
stop-engine) systemctl stop "$engine";;
cleanup)
    systemctl stop "$engine" "$launch" || true
    ip netns del "$gateway" || true
    ip netns del "$peer" || true
    ip link del f22ingress 2>/dev/null || true
    [[ -d $root && ! -L $root ]] && rm -rf --one-file-system "$root"
    ;;
*) exit 2;;
esac
