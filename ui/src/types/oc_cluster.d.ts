// OCClusterMember is a member of the Operations Center cluster.
export interface OCClusterMember {
  name: string;
  address: string;
  roles: string[];
  last_heartbeat: string;
  leader: boolean;
  offline: boolean;
  file_sets: number;
}

export interface OCClusterJoinToken {
  server_name: string;
  cluster_addresses: string[];
  expiration_date: string;
}
