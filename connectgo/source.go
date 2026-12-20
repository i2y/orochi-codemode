package connectgo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"
	"github.com/i2y/orochi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	codemode "github.com/i2y/orochi-codemode"
)

// A Source is RPCs that the programs of execute can call, and the client that
// calls them, or the operations of REST APIs, which OpenAPI returns. One MCP
// server can have those of several sources: the RPCs of this server, those
// of services that others serve, and REST APIs.
type Source struct {
	// Client calls the RPCs, through its transport and its interceptors.
	Client *connect.Client
	// Specs are the RPCs. The programs see those that are unary or
	// server-streaming and whose Schema is a Protobuf method. Take some
	// away to hide them.
	Specs []connect.Spec
	// Header names the headers of the MCP request that each call carries.
	Header []string

	local bool       // the RPCs run in this process
	apis  []*restAPI // of OpenAPI
}

// Server returns the Source of the RPCs of server, which run in this process,
// through the interceptors of server. Each call carries the Authorization
// header of the MCP request, so that the interceptors check the caller as
// for a call over the network. Register the handlers of server first.
func Server(server *connect.Server) Source {
	return Source{
		Client: connect.NewClient(connectinprocess.New(server)),
		Specs:  slices.Collect(server.Specs()),
		Header: []string{"Authorization"},
		local:  true,
	}
}

// Remote returns the Source of services that another server serves and
// client calls, such as over connecthttp.NewTransport, by Connect, gRPC or
// gRPC-Web. files has the descriptors of the services, which are full names
// such as "acme.billing.v1.BillingService": protoregistry.GlobalFiles has
// those of the generated code in the binary, and FilesFromSet those of an
// image that buf build writes, which needs no generated code.
//
// The calls carry no header of the MCP request, whose credentials are for
// this server: give client those of the service, in an interceptor or in its
// HTTP client.
func Remote(client *connect.Client, files *protoregistry.Files, services ...protoreflect.FullName) (Source, error) {
	if client == nil || files == nil {
		return Source{}, errors.New("connectgo: Remote takes a client and the descriptors of the services")
	}
	src := Source{Client: client}
	for _, name := range services {
		d, err := files.FindDescriptorByName(name)
		if err != nil {
			return Source{}, fmt.Errorf("connectgo: no service %s in the descriptors: %w", name, err)
		}
		sd, ok := d.(protoreflect.ServiceDescriptor)
		if !ok {
			return Source{}, fmt.Errorf("connectgo: %s is not a service", name)
		}
		methods := sd.Methods()
		for i := range methods.Len() {
			src.Specs = append(src.Specs, specOf(methods.Get(i)))
		}
	}
	return src, nil
}

// specOf returns the Spec of a method, as generated code makes it.
func specOf(md protoreflect.MethodDescriptor) connect.Spec {
	var st connect.StreamType
	if md.IsStreamingClient() {
		st |= connect.StreamTypeClient
	}
	if md.IsStreamingServer() {
		st |= connect.StreamTypeServer
	}
	var level connect.IdempotencyLevel
	if o, ok := md.Options().(*descriptorpb.MethodOptions); ok {
		level = connect.IdempotencyLevel(o.GetIdempotencyLevel())
	}
	return connect.Spec{
		StreamType:       st,
		IdempotencyLevel: level,
		Schema:           md,
		Procedure:        "/" + string(md.Parent().FullName()) + "/" + string(md.Name()),
	}
}

// MCPTools returns the tools of another MCP server, which session is
// connected to, as functions of the programs of execute: give them to
// ExecOptions.Tools. The name of each function is prefix and the name of the
// tool, so that the tools of several servers do not clash. A tool that is not
// read-only, by its annotations, runs alone, with no other call at the same
// time.
func MCPTools(ctx context.Context, session *mcp.ClientSession, prefix string) ([]orochi.Tool, error) {
	var tools []orochi.Tool
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("connectgo: the tools of the MCP server: %w", err)
		}
		params, err := json.Marshal(t.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("connectgo: the schema of the tool %s: %w", t.Name, err)
		}
		name := t.Name
		tool, err := codemode.Tool(prefix+name, t.Description, params, func(ctx context.Context, args string) (string, error) {
			res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(args)})
			if err != nil {
				return "", err
			}
			return toolResult(res)
		})
		if err != nil {
			return nil, fmt.Errorf("connectgo: the tool %s: %w", t.Name, err)
		}
		tool.Mutating = t.Annotations == nil || !t.Annotations.ReadOnlyHint
		tools = append(tools, tool)
	}
	return tools, nil
}

// toolResult returns the result of a tool of an MCP server for a program:
// its structured content in JSON when it has some, else its text, and the
// error of the tool as an error.
func toolResult(res *mcp.CallToolResult) (string, error) {
	var parts []string
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[an image, "+c.MIMEType+"]")
		case *mcp.AudioContent:
			parts = append(parts, "[audio, "+c.MIMEType+"]")
		case *mcp.ResourceLink:
			parts = append(parts, "[a link to "+c.URI+"]")
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else if c.Resource != nil {
				parts = append(parts, "[the resource "+c.Resource.URI+"]")
			}
		}
	}
	text := strings.Join(parts, "\n")
	if res.IsError {
		return "", errors.New(cmp.Or(text, "the tool failed"))
	}
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		return string(b), err
	}
	return text, nil
}
