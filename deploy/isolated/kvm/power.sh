#!/bin/bash
set -euo pipefail
export LC_ALL=C
owner=/run/im-kvm/domain-id
guest() {
    /usr/bin/virsh -c qemu:///system "$1" im-kvm
}
case "$1" in
    start)
        state=$(guest domstate)
        if [[ "$state" == "shut off" ]]; then
            until awk '/^MemAvailable:/ { ready = ($2 >= 4864 * 1024) } END { exit !ready }' /proc/meminfo; do
                sleep 1
            done
            guest start
            guest domid > "$owner"
        elif [[ "$state" != "running" ]]; then
            exit 1
        fi
        until timeout 2 bash -c 'read -r banner </dev/tcp/192.168.243.2/22 && [[ $banner == SSH-2.0-* ]]' 2>/dev/null; do
            sleep 0.5
        done
        ;;
    stop)
        [[ -s "$owner" ]] || exit 0
        id=$(<"$owner")
        [[ "$id" =~ ^[0-9]+$ && $(guest domid) == "$id" ]] || exit 0
        guest shutdown
        while [[ $(guest domid) == "$id" ]]; do
            sleep 1
        done
        ;;
    *) exit 2 ;;
esac
