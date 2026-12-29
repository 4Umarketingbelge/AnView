module anview

go 1.24

require (
	github.com/gorilla/websocket v1.5.1
	golang.org/x/crypto v0.19.0
	golang.org/x/net v0.17.0
	golang.org/x/sys v0.17.0
	rsc.io/qr v0.2.0
)

replace (
	github.com/gorilla/websocket => ./third_party/websocket
	golang.org/x/crypto => ./third_party/crypto
	golang.org/x/net => ./third_party/net
	golang.org/x/sys => ./third_party/sys
	rsc.io/qr => ./third_party/qr
)
