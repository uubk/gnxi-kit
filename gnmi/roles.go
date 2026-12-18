package gnmi

import (
	gpb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/uubk/gnxi-kit/v2/auth"
)

// Roles states the role each method of the gNMI service needs.
func Roles() map[string]auth.Role {
	return map[string]auth.Role{
		gpb.GNMI_Capabilities_FullMethodName: auth.ReadOnly,
		gpb.GNMI_Get_FullMethodName:          auth.ReadOnly,
		gpb.GNMI_Subscribe_FullMethodName:    auth.ReadOnly,
		gpb.GNMI_Set_FullMethodName:          auth.ReadWrite,
	}
}

// Targeted names the methods whose calls are for a target, which a Mux
// resolves.
func Targeted() []string {
	return []string{gpb.GNMI_Capabilities_FullMethodName, gpb.GNMI_Get_FullMethodName, gpb.GNMI_Set_FullMethodName, gpb.GNMI_Subscribe_FullMethodName}
}
