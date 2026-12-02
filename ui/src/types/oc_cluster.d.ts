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
