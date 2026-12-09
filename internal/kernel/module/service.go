package module

import (
	"fmt"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	contract "github.com/WenshuaiDev/things/api/gen/go/things/contract/v1"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	annotations "google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// A Service binds the generated HTTP and gRPC definitions to one implementation.
// The operation, HTTP bindings and license category come from the proto descriptor.
type Service struct {
	spec *grpc.ServiceDesc
	impl any
	http func(*khttp.Server)
}

func Bind[H any](spec *grpc.ServiceDesc, register func(*khttp.Server, H), handler H) Service {
	var mount func(*khttp.Server)
	if register != nil {
		mount = func(server *khttp.Server) { register(server, handler) }
	}
	return Service{spec: spec, impl: handler, http: mount}
}

func (s Service) Name() string { return s.spec.ServiceName }

func (s Service) Mount(http *khttp.Server, rpc grpc.ServiceRegistrar) {
	if s.http != nil {
		s.http(http)
	}
	rpc.RegisterService(s.spec, s.impl)
}

type Route struct {
	Operation string                     `json:"operation"`
	Category  contract.OperationCategory `json:"category"`
	HTTP      []string                   `json:"http,omitempty"`
}

func (s Service) Routes() ([]Route, error) {
	if s.spec == nil || s.impl == nil {
		return nil, fmt.Errorf("missing generated gRPC service definition or implementation")
	}
	t := reflect.TypeOf(s.spec.HandlerType)
	h := reflect.ValueOf(s.impl)
	if t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Interface || !h.Type().Implements(t.Elem()) || (h.Kind() == reflect.Pointer && h.IsNil()) {
		return nil, fmt.Errorf("%s: invalid gRPC implementation %T", s.spec.ServiceName, s.impl)
	}
	found, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(s.spec.ServiceName))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.spec.ServiceName, err)
	}
	desc, ok := found.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a proto service", s.spec.ServiceName)
	}
	var routes []Route
	for i := 0; i < desc.Methods().Len(); i++ {
		m := desc.Methods().Get(i)
		op := "/" + s.spec.ServiceName + "/" + string(m.Name())
		cat, _ := proto.GetExtension(m.Options(), contract.E_OperationCategory).(contract.OperationCategory)
		if !ValidCategory(cat) {
			return nil, fmt.Errorf("%s: missing or invalid operation_category", op)
		}
		r := Route{Operation: op, Category: cat}
		if rule, _ := proto.GetExtension(m.Options(), annotations.E_Http).(*annotations.HttpRule); rule != nil {
			if s.http == nil {
				return nil, fmt.Errorf("%s: missing registrar for declared HTTP binding", op)
			}
			bindings := append([]*annotations.HttpRule{rule}, rule.AdditionalBindings...)
			for _, b := range bindings {
				method, path := httpPattern(b)
				if method == "" || path == "" {
					return nil, fmt.Errorf("%s: invalid HTTP binding", op)
				}
				r.HTTP = append(r.HTTP, method+" "+path)
			}
		}
		routes = append(routes, r)
	}
	if s.http != nil {
		if err := s.checkHTTPRegistrar(routes); err != nil {
			return nil, err
		}
	}
	return routes, nil
}

var constrainedCapture = regexp.MustCompile(`\{([^{}=]+)=([^{}]+)\}`)

// Kratos registers a Google path constraint as a Gorilla capture regexp.
// Inspect the generated registrar before serving. A literal constraint left
// as "{field=value}" would be a catch-all field named "field=value" in Gorilla.
func (s Service) checkHTTPRegistrar(routes []Route) error {
	server := khttp.NewServer()
	s.http(server)
	var registered []string
	if err := server.WalkRoute(func(info khttp.RouteInfo) error {
		registered = append(registered, info.Method+" "+info.Path)
		return nil
	}); err != nil {
		return err
	}
	for _, route := range routes {
		for _, raw := range route.HTTP {
			method, template, _ := strings.Cut(raw, " ")
			want := constrainedCapture.ReplaceAllStringFunc(template, func(capture string) string {
				field, pattern, _ := strings.Cut(capture[1:len(capture)-1], "=")
				segments := strings.Split(pattern, "/")
				for i, segment := range segments {
					switch segment {
					case "*":
						segments[i] = "[^/]+"
					case "**":
						segments[i] = ".*"
					default:
						segments[i] = regexp.QuoteMeta(segment)
					}
				}
				return "{" + field + ":" + strings.Join(segments, "/") + "}"
			})
			i := slices.Index(registered, method+" "+path.Clean(want))
			if i < 0 {
				return fmt.Errorf("%s: generated HTTP registrar does not implement %q (expected %s %s, registered %q)", route.Operation, raw, method, want, registered)
			}
			registered = slices.Delete(registered, i, i+1)
		}
	}
	if len(registered) != 0 {
		return fmt.Errorf("%s: generated HTTP registrar has undeclared bindings %q", s.Name(), registered)
	}
	return nil
}

func ValidCategory(c contract.OperationCategory) bool {
	_, ok := contract.OperationCategory_name[int32(c)]
	return ok && c != contract.OperationCategory_OPERATION_CATEGORY_UNSPECIFIED
}

func httpPattern(rule *annotations.HttpRule) (string, string) {
	switch p := rule.Pattern.(type) {
	case *annotations.HttpRule_Get:
		return "GET", p.Get
	case *annotations.HttpRule_Post:
		return "POST", p.Post
	case *annotations.HttpRule_Put:
		return "PUT", p.Put
	case *annotations.HttpRule_Patch:
		return "PATCH", p.Patch
	case *annotations.HttpRule_Delete:
		return "DELETE", p.Delete
	case *annotations.HttpRule_Custom:
		return p.Custom.GetKind(), p.Custom.GetPath()
	default:
		return "", ""
	}
}
