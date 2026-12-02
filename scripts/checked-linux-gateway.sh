#!/bin/bash
# Run inside the dedicated credential-free Lima fixture guest as its operator.
set -euo pipefail
root=/run/factory-linux-gateway-fixture
gateway=factory-f22-gateway
peer=factory-f22-peer
launch=factory-f22-origin.service
engine=factory-f22-agentgateway.service
asset=/opt/factory/bin/agentgateway
asset_size=92426488
asset_sha256=a797d8d74f7536ba93b3622208e4e868f792f35999c9e1fa7ca4af09fab91e42

fail() { printf '%s\n' "$1" >&2; exit 1; }
measure_runtime() {
    local options
    [[ $(findmnt -rn -T /run -o TARGET,FSTYPE) = '/run tmpfs' ]] ||
        fail 'gateway runtime requires the /run tmpfs mount'
    options=$(findmnt -rn -T /run -o OPTIONS)
    [[ ,$options, = *,noexec,* ]] || fail 'gateway runtime requires the noexec /run mount'
}
require_swap_off() {
    [[ $(wc -l < /proc/swaps) = 1 ]] || fail 'gateway runtime requires inactive guest swap'
}
owned() {
    [[ -d $root && ! -L $root && -f $root/owner && ! -L $root/owner &&
       $(cat "$root/owner") = "$owner" ]]
}
require_owner() { owned || fail 'gateway runtime belongs to another activation'; }
lease_seconds() {
    local expiry
    read -r expiry < "$root/expiry" || return 1
    [[ $expiry =~ ^[1-9][0-9]{0,10}$ && $expiry -gt $EPOCHSECONDS ]] || return 1
    printf '%s\n' "$((expiry - EPOCHSECONDS))"
}
require_timer() {
    [[ $(systemctl show --property=Triggers --value "$lease.timer") = "$lease.service" ]] &&
        systemctl is-active --quiet "$lease.timer" || fail 'gateway lease timer is not active'
    lease_seconds || fail 'gateway lease has expired'
}
absent_unit() {
    [[ $(systemctl show --property=LoadState --value "$1") = not-found ]]
}
owned_link() {
    if [[ -e /sys/class/net/$1 ]]; then ip link del "$1" || return 1; fi
}
owned_namespace() {
    local names
    names=$(ip netns list) || return 1
    if awk '{print $1}' <<< "$names" | grep -Fxq "$1"; then ip netns del "$1" || return 1; fi
}
clean_owned() {
    owned || return 0
    local failed=0 tables initial
    # Retire the file before waiting for service/network cleanup. The
    # independently bounded service also limits any credential in process RAM.
    rm -f -- "$root/upstream.token" || failed=1
    for unit in "$engine" "$launch"; do
        if [[ -f $root/"$unit" ]] && ! absent_unit "$unit"; then
            systemctl stop "$unit" || failed=1
            if ! absent_unit "$unit"; then failed=1; fi
        fi
    done
    if [[ -f $root/gateway-namespace ]]; then owned_namespace "$gateway" || failed=1; fi
    if [[ -f $root/peer-namespace ]]; then owned_namespace "$peer" || failed=1; fi
    if [[ -f $root/ingress-link ]]; then
        owned_link f22ingress || failed=1
        owned_link f22front || failed=1
    fi
    if [[ -f $root/peer-link ]]; then
        owned_link f22uplink || failed=1
        owned_link f22origin || failed=1
    fi
    if [[ -f $root/routed-table ]]; then
        if tables=$(nft list tables); then
            if grep -Fxq 'table ip factory_f22_routed' <<< "$tables"; then
                nft delete table ip factory_f22_routed || failed=1
            fi
        else
            failed=1
        fi
    fi
    if [[ -f $root/prior-forwarding ]]; then
        if read -r initial < "$root/prior-forwarding" && [[ $initial = 0 || $initial = 1 ]]; then
            sysctl -q -w "net.ipv4.ip_forward=$initial" || failed=1
        else
            failed=1
        fi
    fi
    # Keep the owner record on any incomplete cleanup. A timed service racing
    # normal cleanup must recheck that owner after taking the lock.
    ((failed == 0)) || return 1
    if [[ $1 != expire ]] && ! absent_unit "$lease.timer"; then
        systemctl stop "$lease.timer" || return 1
    fi
    rm -rf --one-file-system -- "$root"
}
owner=${2:-}
[[ $owner =~ ^[a-f0-9]{64}$ ]] || fail 'invalid gateway activation identity'
lease="factory-f22-lease-$owner"
# Cleanup must still retire the exact owned file if a trusted administrator
# has changed mount flags or enabled swap since the activation began.
case "${1:-}" in cleanup|expire) ;; *) measure_runtime;; esac
umask 077
lock=$root.lock
[[ ! -L $lock && ( ! -e $lock || $(stat -c '%u:%a:%F' "$lock") = '0:600:regular empty file' ) ]] ||
    fail 'unexpected gateway setup lock'
exec 9>>"$lock"
flock -x 9

verify_asset() {
    for parent in /opt/factory /opt/factory/bin; do
        [[ -d $parent && ! -L $parent && $(stat -c '%u:%a' "$parent") = '0:755' ]] || return 1
    done
    [[ -f $asset && ! -L $asset && $(stat -c '%u:%a:%s' "$asset") = "0:555:$asset_size" ]] || return 1
    printf '%s  %s\n' "$asset_sha256" "$asset" | sha256sum --check --status
}
case "${1:-}" in
asset-state)
    if [[ -e $asset || -L $asset ]]; then
        verify_asset || fail 'existing gateway binary differs from the pinned release'
        printf '%s\n' measured
    else
        printf '%s\n' missing
    fi
    ;;
provision-asset)
    if [[ -e $asset || -L $asset ]]; then
        verify_asset || fail 'existing gateway binary differs from the pinned release'
        exit 0
    fi
    # These bytes are public. Only the gateway executable uses this filesystem.
    for parent in /opt/factory /opt/factory/bin; do
        if [[ ! -e $parent && ! -L $parent ]]; then mkdir -m 0755 "$parent"; fi
        [[ -d $parent && ! -L $parent && $(stat -c '%u:%a' "$parent") = '0:755' ]] ||
            fail 'gateway executable requires a root-owned installation directory'
    done
    incoming=$(mktemp --tmpdir=/opt/factory/bin .agentgateway.XXXXXXXX)
    trap 'rm -f -- "$incoming"' EXIT
    head -c "$((asset_size + 1))" > "$incoming"
    [[ $(stat -c '%s' "$incoming") = "$asset_size" ]]
    printf '%s  %s\n' "$asset_sha256" "$incoming" | sha256sum --check --status
    chmod 0555 "$incoming"
    ln -- "$incoming" "$asset"
    verify_asset
    ;;
setup|setup-routed|setup-external)
    require_swap_off
    verify_asset || fail 'gateway binary requires verified provisioning'
    expiry=${4:-}
    [[ $expiry =~ ^[1-9][0-9]{0,10}$ && $expiry -gt $EPOCHSECONDS &&
       $((expiry - EPOCHSECONDS)) -le 600 && -n ${BASH_EXECUTION_STRING:-} ]] ||
        fail 'gateway lease must end within the next ten minutes'
    routed=false
    if [[ $1 != setup ]]; then
        routed=true
        if [[ $1 = setup-routed ]]; then
            # Only the dedicated VZ fixture's private host alias is eligible.
            [[ $5 = 192.168.5.2 && $6 =~ ^[0-9]{4,5}$ && $6 -ge 1024 && $6 -le 65535 ]]
        else
            [[ $6 = 443 ]]
            /usr/bin/python3 -I -c 'import ipaddress, sys; a = ipaddress.IPv4Address(sys.argv[1]); sys.exit(not (a.is_global and not a.is_multicast and not a.is_reserved and str(a) == sys.argv[1]))' "$5"
        fi
        [[ ! -e /opt/factory/bin/codex && ! -e /home/factoryworker ]]
        [[ $(ip -4 route show default) = 'default via 192.168.5.2 dev eth0 '* ]]
    fi
    uid=${3:-}
    [[ $uid =~ ^[1-9][0-9]{0,9}$ && $uid -le 4294967294 && $uid != 65534 ]] || fail 'invalid relay UID'
    [[ ! -e $root && ! -L $root ]] || fail 'gateway runtime already exists'
    for legacy in /tmp/factory-f22-transfer.tar /var/lib/factory-linux-gateway-fixture; do
        [[ ! -e $legacy && ! -L $legacy ]] || fail 'legacy gateway state requires operator reconciliation'
    done
    names=$(ip netns list)
    if awk '{print $1}' <<< "$names" | grep -Fx -e "$gateway" -e "$peer" >/dev/null; then
        fail 'existing gateway namespace'
    fi
    for link in f22ingress f22front f22uplink f22origin; do
        [[ ! -e /sys/class/net/$link ]] || fail 'existing gateway network link'
    done
    tables=$(nft list tables)
    if grep -Fxq 'table ip factory_f22_routed' <<< "$tables"; then fail 'existing gateway routing table'; fi
    absent_unit "$engine" && absent_unit "$launch" || fail 'existing gateway service unit'
    mkdir -m 0711 -- "$root"
    printf '%s\n' "$owner" > "$root/owner"
    trap 'status=$?; if ((status != 0)); then clean_owned cleanup; fi' EXIT
    [[ $(findmnt -rn -T "$root" -o TARGET,FSTYPE) = '/run tmpfs' ]]
    printf '%s\n' "$expiry" > "$root/expiry"
    remaining=$(lease_seconds)
    calendar=$(date -u -d "@$expiry" '+%Y-%m-%d %H:%M:%S UTC')
    systemd-run --quiet --collect --unit="$lease" --expand-environment=no --property=Type=oneshot \
        --timer-property=RemainAfterElapse=no --timer-property=AccuracySec=1ms \
        --on-calendar="$calendar" --on-active="${remaining}s" \
        /bin/bash -c "$BASH_EXECUTION_STRING" factory-gateway expire "$owner"
    remaining=$(require_timer)
    # A blocked or partial host transfer cannot keep the lease lock occupied
    # indefinitely. No credential bytes are read before the timer is active.
    timeout --kill-after=1 "${remaining}s" tar --extract --no-same-owner --no-same-permissions -f - -C "$root"
    cd "$root"
    chmod 0444 issuer.pem route.yaml
    chown nobody:nogroup upstream.token
    chmod 0400 upstream.token
    mkdir -m 0700 bridge
    chown "$uid" bridge
    touch gateway-namespace
    ip netns add "$gateway"
    if ! "$routed"; then
        touch peer-namespace
        ip netns add "$peer"
    fi
    touch ingress-link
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
        destination=$5
        destination_port=$6
        destination_interface=f22front
        ip -n "$gateway" route add "$destination/32" via 198.18.101.1 dev f22front
        sysctl -n net.ipv4.ip_forward > prior-forwarding
        sysctl -q -w net.ipv4.ip_forward=1
        touch routed-table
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
        touch peer-link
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
        touch "$launch"
        systemd-run --quiet --unit "$launch" --property="StandardOutput=append:$root/peer.jsonl" \
            --property="WorkingDirectory=$root" /usr/sbin/ip netns exec "$peer" \
            /usr/bin/python3 -I "$root/origin.py"
    fi
    require_timer >/dev/null
    touch ready
    ;;
verify)
    require_swap_off
    require_owner
    verify_asset || fail 'gateway binary changed after provisioning'
    require_timer >/dev/null
    [[ -f $root/ready && $(findmnt -rn -T "$root/upstream.token" -o TARGET,FSTYPE) = '/run tmpfs' ]]
    ;;
start)
    require_swap_off
    require_owner
    verify_asset || fail 'gateway binary changed after provisioning'
    cd "$root"
    [[ -f ready ]] && absent_unit "$engine" || fail 'gateway setup is incomplete or already running'
    require_timer >/dev/null
    test -S bridge/authorize.sock
    chown root:nogroup bridge
    chmod 0710 bridge
    chown nobody:nogroup bridge/authorize.sock
    chmod 0600 bridge/authorize.sock
    remaining=$(require_timer)
    read -r expiry < expiry
    touch "$engine"
    systemd-run --quiet --unit "$engine" --property="StandardOutput=append:$root/gateway.log" \
        --property="StandardError=append:$root/gateway.log" --property="WorkingDirectory=$root" --property=LimitCORE=0 \
        --property="RuntimeMaxSec=${remaining}s" --property=TimeoutStopSec=3s --property=Restart=no \
        /usr/sbin/ip netns exec "$gateway" /usr/bin/setpriv --reuid nobody --regid nogroup \
        --clear-groups --no-new-privs --bounding-set=-all /usr/bin/env -i PATH=/usr/bin:/bin \
        /bin/bash -c '((EPOCHSECONDS < $1)) || exit 1; shift; exec "$@"' sentinel "$expiry" \
        "$asset" -f "$root/route.yaml"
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
stop-engine)
    require_owner
    [[ -f $root/$engine ]]
    systemctl stop "$engine"
    ;;
logs)
    if ! owned; then exit 3; fi
    [[ -f $root/gateway.log && ! -L $root/gateway.log ]]
    exec 8< "$root/gateway.log"
    # The descriptor stays on this owner's file if the lease retires it.
    # A blocked host reader must not keep expiry from taking the lock.
    flock -u 9
    cat <&8
    ;;
cleanup|expire) clean_owned "$1";;
*) exit 2;;
esac
