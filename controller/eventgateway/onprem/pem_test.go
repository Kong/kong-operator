package onprem

import "strconv"

// pemCertificate and pemKey are a self-signed certificate and its key, for
// the entities whose certificates and keys must be PEM.
const (
	pemCertificate = `-----BEGIN CERTIFICATE-----
MIIBUzCB+qADAgECAhRORNFbM5FyNEAFqSNrRosDPKA7JDAKBggqhkjOPQQDAjAP
MQ0wCwYDVQQDDAR0ZXN0MCAXDTI2MTIwOTE0MjY1NloYDzIxMjYxMTE1MTQyNjU2
WjAPMQ0wCwYDVQQDDAR0ZXN0MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE+7CZ
0CD6BZ570JsdwlAO9QdPceJxl0p3RCOpMWBmh0YibMkrRX9SpQ4kSfI7LO2LwG7L
9hg6ijOvCSFx2wVdyaMyMDAwHQYDVR0OBBYEFMyDkS4tK/HLViM/nkWsqmhUUaIl
MA8GA1UdEwEB/wQFMAMBAf8wCgYIKoZIzj0EAwIDSAAwRQIhALVunO56ERMiyTUx
kwYCyMSUaVJoT0hyDbpCbhiBJUI/AiAUk4W7S/5Cjc+Y/KpwWYnLXI+/xgnBGo3w
VRjFnKt84A==
-----END CERTIFICATE-----
`
	pemKey = `-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg8a+28izq6REzDwBj
pNDwRaD0ux2WU5xWgQ4CxeaavwGhRANCAAT7sJnQIPoFnnvQmx3CUA71B09x4nGX
SndEI6kxYGaHRiJsyStFf1KlDiRJ8jss7YvAbsv2GDqKM68JIXHbBV3J
-----END PRIVATE KEY-----
`
)

// quoted returns the value as a YAML double-quoted string.
func quoted(value string) string {
	return strconv.Quote(value)
}
