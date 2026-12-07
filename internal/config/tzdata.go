package config

// The embedded time zone database lets system.timezone be validated offline
// and on hosts without one.
import _ "time/tzdata"
