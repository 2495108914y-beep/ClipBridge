module local/clipbridge/windows

go 1.25.0

require (
	clipbridge.local/dataroot v0.0.0
	clipbridge.local/update v0.0.0
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e
	golang.org/x/sys v0.42.0
)

replace clipbridge.local/update => ../update

replace clipbridge.local/dataroot => ../data-root
