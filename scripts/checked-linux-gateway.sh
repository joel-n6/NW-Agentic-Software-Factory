#!/bin/bash
# Run inside the dedicated credential-free Lima fixture guest as its operator.
set -euo pipefail
root=/var/lib/factory-linux-gateway-fixture
gateway=factory-f22-gateway
peer=factory-f22-peer
launch=factory-f22-origin.service
engine=factory-f22-agentgateway.service

case "${1:-}" in
setup|setup-routed|setup-external)
    routed=false
    if [[ $1 != setup ]]; then
        routed=true
        if [[ $1 = setup-routed ]]; then
            # Only the dedicated VZ fixture's private host alias is eligible.
            [[ $3 = 192.168.5.2 && $4 =~ ^[0-9]{4,5}$ && $4 -ge 1024 && $4 -le 65535 ]]
        else
            [[ $4 = 443 ]]
            /usr/bin/python3 -I -c 'import ipaddress, sys; a = ipaddress.IPv4Address(sys.argv[1]); sys.exit(not (a.is_global and not a.is_multicast and not a.is_reserved and str(a) == sys.argv[1]))' "$3"
        fi
        [[ ! -e /opt/factory/bin/codex && ! -e /home/factoryworker ]]
        [[ $(ip -4 route show default) = 'default via 192.168.5.2 dev eth0 '* ]]
        ! nft list table ip factory_f22_routed >/dev/null 2>&1
    fi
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
    if ! "$routed"; then ip netns add "$peer"; fi
    ip link add f22ingress type veth peer name f22front
    ip link set f22front netns "$gateway"
    ip addr add 198.18.101.1/30 dev f22ingress
    ip link set f22ingress up
    ip -n "$gateway" addr add 198.18.101.2/30 dev f22front
    destination=198.18.101.6
    destination_port=18443
    destination_interface=f22uplink
    ip -n "$gateway" link set f22front up
    ip -n "$gateway" link set lo up
    if "$routed"; then
        destination=$3
        destination_port=$4
        destination_interface=f22front
        ip -n "$gateway" route add "$destination/32" via 198.18.101.1 dev f22front
        sysctl -n net.ipv4.ip_forward > prior-forwarding
        sysctl -q -w net.ipv4.ip_forward=1
        nft -f - <<RULES
table ip factory_f22_routed {
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "f22ingress" oifname "eth0" ip saddr 198.18.101.2/32 ip daddr $destination/32 tcp dport $destination_port accept
    iifname "f22ingress" drop
    iifname "eth0" oifname "f22ingress" ip saddr $destination/32 tcp sport $destination_port ct state established accept
    oifname "f22ingress" drop
  }
  chain postroute {
    type nat hook postrouting priority srcnat; policy accept;
    iifname "f22ingress" oifname "eth0" ip saddr 198.18.101.2/32 ip daddr $destination/32 tcp dport $destination_port masquerade
  }
}
RULES
    else
        ip link add f22uplink type veth peer name f22origin
        ip link set f22uplink netns "$gateway"
        ip link set f22origin netns "$peer"
        ip -n "$gateway" addr add 198.18.101.5/30 dev f22uplink
        ip -n "$peer" addr add 198.18.101.6/30 dev f22origin
        ip -n "$gateway" link set f22uplink up
        ip -n "$peer" link set f22origin up
        ip -n "$peer" link set lo up
    fi
    ip netns exec "$gateway" nft -f - <<RULES
table inet factory {
  chain outbound {
    type filter hook output priority 0; policy drop;
    oifname "f22front" ip daddr 198.18.101.1/32 ct state established accept
    oifname "$destination_interface" ip daddr $destination/32 tcp dport $destination_port counter accept
  }
  chain inbound {
    type filter hook input priority 0; policy drop;
    iifname "f22front" ip saddr 198.18.101.1/32 tcp dport 18191 accept
    ct state established,related accept
  }
}
RULES
    if ! "$routed"; then
        systemd-run --quiet --unit "$launch" --property="StandardOutput=append:$root/peer.jsonl" \
            --property="WorkingDirectory=$root" /usr/sbin/ip netns exec "$peer" \
            /usr/bin/python3 -I "$root/origin.py"
    fi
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
    if [[ -f $root/prior-forwarding ]]; then
        nft delete table ip factory_f22_routed 2>/dev/null || true
        read -r initial < "$root/prior-forwarding"
        [[ $initial = 0 || $initial = 1 ]]
        sysctl -q -w "net.ipv4.ip_forward=$initial"
    fi
    [[ -d $root && ! -L $root ]] && rm -rf --one-file-system "$root"
    ;;
*) exit 2;;
esac
