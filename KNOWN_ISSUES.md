# Known limits

- A target serves one configuration module and any number of state modules. Only telemetry reads and subscriptions support wildcard paths. Set does not support `union_replace`.
- A scrape sorts one metric family in memory at a time. Collectors must bound the number of distinct label sets in a family.
- Trees carry explicit values. YANG defaults are declared in the module, not materialized in snapshots.
- Leafrefs address explicit values through module-local paths without predicates. The backend checks names that refer across targets.
- Gateway Credentialz rotates existing password accounts; the gateway has no SSH host keys, authorized keys or principals. Target backends decide which SSH credentials they support.
- A Set that rotates the login password of a target proves it with a fresh login by that password alone, also where the target logs in with a private key; a switch that accepts public keys only refuses that login, and so the Set.
- A Kubernetes store patches a key without a resourceVersion precondition: two gateways that share one ConfigMap or Secret can overwrite each other's value of the same key. Run one replica per object.
- Certz writes a certificate and its key in two files one after the other when -tls names a directory; a crash between the renames leaves a pair that does not match, which the next start refuses. A Secret holding both changes in one patch.
- Certz saves client CAs in the TLS location and CRLs with the profiles in the secrets. A failure between those writes can leave new CAs with old CRLs on restart.
