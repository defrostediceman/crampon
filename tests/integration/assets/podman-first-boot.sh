#!/bin/sh
# Check the pod, restart, and check that it came back. Crampon runs a first-boot
# script again at the next boot if it fails, so exiting 1 brings this one back.
fail() { podman ps -a > /dev/console 2>&1; echo "CRAMPON-PODMAN-FAILED: $*" > /dev/console; poweroff; exit 0; }
for _ in $(seq 30); do
	wget -q -O /dev/null http://127.0.0.1:8080/group && break
	sleep 1
done
wget -q -O /dev/null http://127.0.0.1:8080/group || fail "no answer"
[ "$(podman ps -q --filter pod=web | wc -l)" = 3 ] || fail "not every container is running"
[ ! -e /var/lib/crampon/images ] || fail "the downloaded copy is still there"
if [ -e /var/lib/restarted ]; then
	podman exec web-server cat /data || fail "the pod was made again"
	echo "CRAMPON-PODMAN-OK" > /dev/console
	exit 0
fi
podman exec web-server touch /data || fail "podman exec"
touch /var/lib/restarted
sync
reboot
exit 1
