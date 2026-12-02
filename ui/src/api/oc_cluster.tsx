import { OCClusterMember } from "types/oc_cluster";
import { processResponse } from "util/response";

export const fetchOCClusterMembers = (): Promise<OCClusterMember[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/membership/members`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};
