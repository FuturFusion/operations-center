import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { useFormik } from "formik";
import { SystemNetwork } from "types/settings";

interface Props {
  network?: SystemNetwork;
  onSubmit: (values: SystemNetwork) => void;
}

const SystemNetworkForm: FC<Props> = ({ network, onSubmit }) => {
  const formikInitialValues: SystemNetwork = {
    address: network?.address ?? "",
    rest_server_address: network?.rest_server_address ?? "",
    cluster_address: network?.cluster_address ?? "",
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    onSubmit: (values: SystemNetwork) => {
      onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="rest_server_endoint">
            <Form.Label>REST API listen address</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Address and port that the REST API listens on, for example{" "}
              <code>:8443</code>. The host must be an IP address. Without a
              host, the REST API listens on all addresses. Without a port, it
              uses port 8443. If it is empty, the REST API is only available on
              the local Unix socket.
            </Form.Text>
            <Form.Control
              type="text"
              name="rest_server_address"
              value={formik.values.rest_server_address}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={
                !!formik.errors.rest_server_address &&
                formik.touched.rest_server_address
              }
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.rest_server_address}
            </Form.Control.Feedback>
          </Form.Group>
          <Form.Group className="mb-3" controlId="address">
            <Form.Label>Operations Center URL</Form.Label>
            <Form.Text muted className="d-block mb-1">
              URL that the managed servers and the BMCs use to connect to
              Operations Center, for example{" "}
              <code>https://operations-center.example.com:8443</code>. It is
              required if the REST API listen address is set or if Operations
              Center is clustered.
            </Form.Text>
            <Form.Control
              type="text"
              name="address"
              value={formik.values.address}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={!!formik.errors.address && formik.touched.address}
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.address}
            </Form.Control.Feedback>
          </Form.Group>
          {formik.values.cluster_address && (
            <Form.Group className="mb-3" controlId="cluster_address">
              <Form.Label>Cluster address</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Address and port of this member for the communication within the
                Operations Center cluster. Operations Center sets it when you
                enable clustering or join a cluster.
              </Form.Text>
              <Form.Control
                type="text"
                value={formik.values.cluster_address}
                readOnly
                disabled
              />
            </Form.Group>
          )}
        </Form>
      </div>
      <div className="fixed-footer p-3">
        <Button
          className="float-end"
          variant="success"
          onClick={() => formik.handleSubmit()}
        >
          Submit
        </Button>
      </div>
    </div>
  );
};

export default SystemNetworkForm;
