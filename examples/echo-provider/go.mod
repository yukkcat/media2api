module example.com/media2api-echo-provider

go 1.26.0

require github.com/yukkcat/media2api v0.0.0

require (
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/text v0.42.0 // indirect
)

replace github.com/yukkcat/media2api => ../..
