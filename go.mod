module github.com/onohiroki/go-mrbvm

go 1.24

require (
	github.com/dlclark/regexp2 v1.11.5
	github.com/onohiroki/go-mrbc v0.1.2
)

retract v0.1.1 // published go.sum did not match the module checksum

require (
	github.com/danielgatis/go-ruby-prism v1.3.0 // indirect
	github.com/tetratelabs/wazero v1.9.0 // indirect
)

replace github.com/onohiroki/go-mrbc => ../go-mrbc
