package gnsi

import (
	"testing"

	apb "github.com/openconfig/gnsi/acctz"
	azpb "github.com/openconfig/gnsi/authz"
	cpb "github.com/openconfig/gnsi/certz"
	crpb "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc"
)

// Every method of a service states its role: the gate refuses one that
// states none.
func TestRolesCoverEveryMethod(t *testing.T) {
	roles := Roles()
	for _, desc := range []grpc.ServiceDesc{cpb.Certz_ServiceDesc, apb.Acctz_ServiceDesc, apb.AcctzStream_ServiceDesc, crpb.Credentialz_ServiceDesc, azpb.Authz_ServiceDesc} {
		var names []string
		for _, m := range desc.Methods {
			names = append(names, m.MethodName)
		}
		for _, s := range desc.Streams {
			names = append(names, s.StreamName)
		}
		for _, n := range names {
			if _, ok := roles["/"+desc.ServiceName+"/"+n]; !ok {
				t.Errorf("%s/%s states no role", desc.ServiceName, n)
			}
		}
	}
}
