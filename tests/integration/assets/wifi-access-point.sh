#!/bin/sh
# access-point: load the radios and start the access point, with WPA2
# access-point wpa3: only WPA3 from now on, and only by hash-to-element
set -x
if [ "$1" = wpa3 ]; then
	kill "$(cat /run/hostapd.pid)"
	sleep 2
	keys="wpa_key_mgmt=SAE ieee80211w=2 sae_pwe=1"
else
	sleep 8
	modprobe mac80211_hwsim radios=2
	sleep 2
	unshare -n sleep 900 &
	echo $! > /run/ap.pid
	sleep 1
	iw phy "$(cat /sys/class/net/wlan1/phy80211/name)" set netns "$(cat /run/ap.pid)"
	keys="wpa_key_mgmt=WPA-PSK"
fi
inside() { nsenter -t "$(cat /run/ap.pid)" -n "$@"; }
cat > /run/hostapd.conf <<CONF
interface=wlan1
ssid=Crampon 5" #1
country_code=GB
hw_mode=g
channel=1
wpa=2
rsn_pairwise=CCMP
wpa_passphrase=correct"horse #battery
$(printf '%s\n' $keys)
CONF
inside hostapd -B -P /run/hostapd.pid /run/hostapd.conf
[ "$1" != wpa3 ] || exit 0
inside ip addr add 192.0.2.1/24 dev wlan1
