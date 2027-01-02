package model

// RegistryCredential is the registry credential a [DeploySpec] carries, password included.
type RegistryCredential struct {
	Server   string `json:"server"`
	Username string `json:"username"`
	Password string `json:"password"`
}
