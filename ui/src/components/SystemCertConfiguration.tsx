import { useQuery, useQueryClient } from "@tanstack/react-query";
import { fetchSystemCertificate, updateSystemCertificate } from "api/settings";
import SystemCertForm from "components/SystemCertForm";
import SystemCertOverview from "components/SystemCertOverview";
import { useNotification } from "context/notificationContext";
import { SystemCertificatePost } from "types/settings";
import { errorMessage } from "util/response";
import QueryError from "components/QueryError";

const SystemCertConfiguration = () => {
  const { notify } = useNotification();
  const queryClient = useQueryClient();

  const onSubmit = (certificate: SystemCertificatePost) => {
    updateSystemCertificate(JSON.stringify(certificate, null, 2))
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`System certificate updated`);
          queryClient.invalidateQueries({ queryKey: ["system_certificate"] });
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        notify.error(`Error during system certificate update: ${e}`);
      });
  };

  const {
    data: certificate = undefined,
    error,
    isLoading,
  } = useQuery({
    queryKey: ["system_certificate"],
    queryFn: () => fetchSystemCertificate(),
  });

  if (isLoading) {
    return <div>Loading...</div>;
  }

  if (error) {
    return <QueryError error={error} label="the system certificate" />;
  }

  return (
    <>
      <SystemCertOverview certificate={certificate} />
      <div className="form-container">
        <p>
          By default, Operations Center uses a self-signed TLS certificate that
          it creates itself. To replace it, enter a PEM encoded X509 certificate
          and its key. If ACME is active, Operations Center replaces the
          certificate automatically.
        </p>
      </div>
      <SystemCertForm onSubmit={onSubmit} />
    </>
  );
};

export default SystemCertConfiguration;
