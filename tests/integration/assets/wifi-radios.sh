#!/sbin/openrc-run
# Two radios, wlan0 for the image and wlan1 for an access point with WPA2, in a
# network namespace of its own. Both take their time.
depend() {
	need localmount
	after bootmisc
	before crampon-wifi
}

start() {
	/usr/libexec/access-point >/run/ap.log 2>&1 &
}
