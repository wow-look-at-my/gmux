module github.com/wow-look-at-my/go-tmux

go 1.26.0

require (
	github.com/clipperhouse/displaywidth v0.11.0
	github.com/jcmturner/gofork v1.7.6
	github.com/jcmturner/gokrb5/v8 v8.4.4
	github.com/klauspost/compress v1.20.5
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.0.9
	github.com/stretchr/testify v1.12.1
	github.com/wow-look-at-my/go-containers v0.0.0
	github.com/wow-look-at-my/simple-stats-api v0.0.0
	github.com/wow-look-at-my/tml v0.0.0
	golang.org/x/crypto v0.62.0
	golang.org/x/sys v0.51.0
)

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/hashicorp/go-uuid v1.0.3 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/jcmturner/aescts/v2 v2.0.0 // indirect
	github.com/jcmturner/dnsutils/v2 v2.0.0 // indirect
	github.com/jcmturner/rpc/v2 v2.0.3 // indirect
	github.com/wow-look-at-my/go-fs-tree-fast v0.0.0 // indirect
	github.com/wow-look-at-my/xml-validator/reader v0.0.0 // indirect
	github.com/wow-look-at-my/xml-validator/validator v0.0.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/net v0.65.0 // indirect
)

// The ssh protocol under sshc is the fork's, and only its master carries it: v0.0.0 follows master, not a release.
replace golang.org/x/crypto => github.com/wow-look-at-my/go-crypto v0.0.0

godebug requires-go-toolchain=1 // upstream go cannot build this module: run go-toolchain
