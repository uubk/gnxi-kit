// Package gnsi serves the gNSI services of a gateway. Certz rotates the TLS
// certificate of the gateway's own gRPC server and the CAs it trusts for
// client certificates, and keeps what a client finalizes where the TLS
// flags name them, read again at the start. Acctz accounts for the calls of
// the server and the lines they type on a switch. Authz narrows what the
// roles admit by a policy, kept in the gNSI store. Credentialz rotates the SSH
// credentials of a switch, with the Keys of its kind.
package gnsi

import (
	apb "github.com/openconfig/gnsi/acctz"
	azpb "github.com/openconfig/gnsi/authz"
	cpb "github.com/openconfig/gnsi/certz"
	crpb "github.com/openconfig/gnsi/credentialz"

	"github.com/uubk/gnxi-kit/v2/auth"
)

// Roles states the role each method needs. What changes how the gateway
// authenticates needs auth.Admin, and so do the methods that are not
// implemented, as in gnoi.Roles.
func Roles() map[string]auth.Role {
	return map[string]auth.Role{
		cpb.Certz_Rotate_FullMethodName:                          auth.Admin,
		cpb.Certz_AddProfile_FullMethodName:                      auth.Admin,
		cpb.Certz_DeleteProfile_FullMethodName:                   auth.Admin,
		cpb.Certz_GetProfileList_FullMethodName:                  auth.ReadOnly,
		cpb.Certz_CanGenerateCSR_FullMethodName:                  auth.ReadOnly,
		cpb.Certz_GetIntegrityManifest_FullMethodName:            auth.Admin,
		apb.Acctz_RecordSubscribe_FullMethodName:                 auth.Admin,
		apb.AcctzStream_RecordSubscribe_FullMethodName:           auth.Admin,
		crpb.Credentialz_RotateAccountCredentials_FullMethodName: auth.Admin,
		crpb.Credentialz_RotateHostParameters_FullMethodName:     auth.Admin,
		crpb.Credentialz_CanGenerateKey_FullMethodName:           auth.ReadOnly,
		crpb.Credentialz_GetPublicKeys_FullMethodName:            auth.ReadOnly,
		azpb.Authz_Rotate_FullMethodName:                         auth.Admin,
		azpb.Authz_Probe_FullMethodName:                          auth.ReadOnly,
		azpb.Authz_Get_FullMethodName:                            auth.ReadOnly,
	}
}

// Targeted states what the methods of the services reach: those of
// Credentialz one switch, the others the gateway itself.
func Targeted() map[string]bool {
	return map[string]bool{
		crpb.Credentialz_RotateAccountCredentials_FullMethodName: true,
		crpb.Credentialz_RotateHostParameters_FullMethodName:     true,
		crpb.Credentialz_CanGenerateKey_FullMethodName:           true,
		crpb.Credentialz_GetPublicKeys_FullMethodName:            true,
	}
}
