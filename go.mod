module deepgo

go 1.27.5

replace golang.org/x/sys => github.com/golang/sys v0.30.0

replace golang.org/x/image => github.com/golang/image v0.23.0

require (
	github.com/creack/pty v1.1.24
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	github.com/ledongthuc/pdf v0.0.0-20261209143936-5d80f2d4399e
	github.com/teambition/rrule-go v1.8.2
	golang.org/x/image v0.0.0-00010101000000-000000000000
	golang.org/x/sys v0.0.0-20210218145245-beda7e5e158e
)

require (
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
	golang.org/x/text v0.34.0 // indirect
)

replace golang.org/x/text => github.com/golang/text v0.22.0
