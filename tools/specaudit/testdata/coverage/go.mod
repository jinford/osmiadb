module example.com/fx

go 1.27

require (
	connectrpc.com/connect/v2 v2.0.0
	google.golang.org/genproto/googleapis/rpc v0.0.0
)

replace (
	connectrpc.com/connect/v2 => ./third_party/connect
	google.golang.org/genproto/googleapis/rpc => ./third_party/rpc
)
