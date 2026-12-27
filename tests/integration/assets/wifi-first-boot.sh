#!/bin/sh
# The image joined the access point with WPA2 by itself, before this script,
# which needs the network. It then has to follow it to WPA3.
fail() { { echo "CRAMPON-WIFI-FAILED: $*"; wpa_cli -i wlan0 status; ip addr; cat /run/ap.log; } > /dev/console 2>&1; poweroff; exit 0; }
reach() { wpa_cli -i wlan0 status | grep -qx "key_mgmt=$1" && ping -c 1 -W 2 -I wlan0 192.0.2.1; }
[ "$(stat -c %a:%U /etc/wpa_supplicant/wpa_supplicant.conf)" = 600:root ] || fail "the passphrase's file mode"
reach WPA2-PSK >/dev/null || fail "no WPA2 connection when the script started"
iw reg get | grep -q '^country GB' || fail "country: $(iw reg get)"
/usr/libexec/access-point wpa3 >> /run/ap.log 2>&1
i=0
until reach SAE >/dev/null; do
	i=$((i + 1)); [ $i -lt 90 ] || fail "no WPA3 connection"
	sleep 1
done
echo "CRAMPON-WIFI-OK wpa2 wpa3" > /dev/console
