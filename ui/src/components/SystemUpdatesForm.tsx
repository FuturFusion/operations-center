import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { useFormik } from "formik";
import ChannelSelect from "components/ChannelSelect";
import { SystemUpdates } from "types/settings";

interface Props {
  updates?: SystemUpdates;
  onSubmit: (values: SystemUpdates) => void;
}

const SystemUpdatesForm: FC<Props> = ({ updates, onSubmit }) => {
  const formikInitialValues: SystemUpdates = {
    source: updates?.source ?? "",
    signature_verification_root_ca:
      updates?.signature_verification_root_ca ?? "",
    filter_expression: updates?.filter_expression ?? "",
    file_filter_expression: updates?.file_filter_expression ?? "",
    server_default_channel: updates?.server_default_channel ?? "",
    updates_default_channel: updates?.updates_default_channel ?? "",
    image_server_authentication_by_query_param:
      updates?.image_server_authentication_by_query_param ?? false,
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    onSubmit: (values: SystemUpdates) => {
      onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="source">
            <Form.Label>Update source URL</Form.Label>
            <Form.Text muted className="d-block mb-1">
              URL of the update source. Before Operations Center saves a change,
              it tests the connection to the update source.
            </Form.Text>
            <Form.Control
              type="text"
              name="source"
              value={formik.values.source}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <Form.Group
            className="mb-3"
            controlId="signature_verification_root_ca"
          >
            <Form.Label>Update signature root CA</Form.Label>
            <Form.Text muted className="d-block mb-1">
              PEM encoded root CA certificate that verifies the signature of the
              updates from the update source.
            </Form.Text>
            <Form.Control
              type="text"
              as="textarea"
              rows={10}
              name="signature_verification_root_ca"
              value={formik.values.signature_verification_root_ca}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <Form.Group
            className="mb-1 d-flex align-items-center gap-2"
            controlId="authentication_by_param"
          >
            <Form.Check
              type="checkbox"
              name="image_server_authentication_by_query_param"
              checked={formik.values.image_server_authentication_by_query_param}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
            <Form.Label className="me-2 mb-0">
              Send the authentication token as a query parameter
            </Form.Label>
          </Form.Group>
          <Form.Text muted className="d-block mb-3">
            If Operations Center runs on Hypervisor OS, it authenticates at the
            update source with a token of its host. By default, it sends the
            token in an HTTP header. Use this for an update source that does not
            accept the header.
          </Form.Text>
          <Form.Group className="mb-3" controlId="filter_expression">
            <Form.Label>Filter expression</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Operations Center downloads only the updates that match, for
              example <code>"stable" in upstream_channels</code>. If it is
              empty, Operations Center downloads all updates.
            </Form.Text>
            <Form.Control
              type="text"
              name="filter_expression"
              value={formik.values.filter_expression}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <Form.Group className="mb-3" controlId="file_filter_expression">
            <Form.Label>File filter expression</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Operations Center downloads only the update files that match, for
              example{" "}
              <code>applies_to_architecture(architecture, "x86_64")</code>. If
              it is empty, Operations Center downloads all files.
            </Form.Text>
            <Form.Control
              type="text"
              name="file_filter_expression"
              value={formik.values.file_filter_expression}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <ChannelSelect
            formClasses="mb-3"
            label="Default channel for new servers and clusters"
            hint="Operations Center assigns this channel to new servers, clusters and tokens. Empty means stable."
            value={formik.values.server_default_channel}
            onChange={(val) =>
              formik.setFieldValue("server_default_channel", val)
            }
          />
          <ChannelSelect
            formClasses="mb-3"
            label="Default channel for new updates"
            hint="Operations Center assigns each new update to this channel. Empty means stable."
            value={formik.values.updates_default_channel}
            onChange={(val) =>
              formik.setFieldValue("updates_default_channel", val)
            }
          />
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

export default SystemUpdatesForm;
