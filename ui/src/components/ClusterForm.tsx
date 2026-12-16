import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { FormikErrors, useFormik } from "formik";
import ChannelSelect from "components/ChannelSelect";
import KeyValueWidget from "components/KeyValueWidget";
import RestoreModeSelect from "components/RestoreModeSelect";
import { Cluster, ClusterFormValues } from "types/cluster";
import { validateConnectionURL } from "util/cluster";

interface Props {
  cluster?: Cluster;
  onRename: (newName: string) => void;
  onSubmit: (values: ClusterFormValues) => void;
}

const ClusterForm: FC<Props> = ({ cluster, onRename, onSubmit }) => {
  const formikInitialValues = {
    name: cluster?.name || "",
    connection_url: cluster?.connection_url || "",
    channel: cluster?.channel || "",
    description: cluster?.description || "",
    properties: cluster?.properties || {},
    post_restore_delay:
      cluster?.config.rolling_restart.post_restore_delay || "",
    restore_mode: cluster?.config.rolling_restart.restore_mode || "",
  };

  const validateForm = (
    values: ClusterFormValues,
  ): FormikErrors<ClusterFormValues> => {
    const errors: FormikErrors<ClusterFormValues> = {};

    const connectionURLError = validateConnectionURL(values.connection_url);
    if (connectionURLError) {
      errors.connection_url = connectionURLError;
    }

    return errors;
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    validate: validateForm,
    onSubmit: (values: ClusterFormValues) => {
      onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="name">
            <Form.Label>Name</Form.Label>
            <div className="d-flex align-items-center gap-2">
              <Form.Control
                type="text"
                name="name"
                value={formik.values.name}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
                isInvalid={!!formik.errors.name && formik.touched.name}
              />
              <Form.Control.Feedback type="invalid">
                {formik.errors.name}
              </Form.Control.Feedback>
              <Button
                className="float-end"
                variant="success"
                onClick={() => onRename(formik.values.name)}
              >
                Rename
              </Button>
            </div>
          </Form.Group>
          <Form.Group className="mb-3" controlId="description">
            <Form.Label>Description</Form.Label>
            <Form.Control
              type="text"
              name="description"
              value={formik.values.description}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <Form.Group className="mb-3" controlId="properties">
            <Form.Label>Properties</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Key value pairs to label the cluster, for example{" "}
              <code>env: lab</code>.
            </Form.Text>
            <KeyValueWidget
              value={formik.values.properties}
              onChange={(value) => formik.setFieldValue("properties", value)}
            />
          </Form.Group>
          <Form.Group className="mb-3" controlId="connection_url">
            <Form.Label>Connection URL</Form.Label>
            <Form.Text muted className="d-block mb-1">
              URL that users use to reach the cluster, for example the address
              of a load balancer. Operations Center shows this URL, but does not
              use it to connect to the cluster.
            </Form.Text>
            <Form.Control
              type="text"
              name="connection_url"
              value={formik.values.connection_url}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={
                !!formik.errors.connection_url && formik.touched.connection_url
              }
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.connection_url}
            </Form.Control.Feedback>
          </Form.Group>
          <ChannelSelect
            formClasses="mb-3"
            hint="Update channel of the cluster. All members follow it. A change also changes the channel of all members."
            value={formik.values.channel}
            onChange={(val) => formik.setFieldValue("channel", val)}
          />
          <h6 className="mt-4">Rolling restart</h6>
          <Form.Text muted className="d-block mb-2">
            How Operations Center restarts the servers one at a time, for
            example during an update.
          </Form.Text>
          <RestoreModeSelect
            formClasses="mb-3"
            value={formik.values.restore_mode}
            onChange={(val) => formik.setFieldValue("restore_mode", val)}
          />
          <Form.Group className="mb-3" controlId="post_restore_delay">
            <Form.Label>Post restore delay</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Time to wait after the restore of a server, before Operations
              Center evacuates the next server, for example <code>15m</code>. If
              it is empty, Operations Center waits 1 minute.
            </Form.Text>
            <Form.Control
              type="text"
              name="post_restore_delay"
              value={formik.values.post_restore_delay}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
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

export default ClusterForm;
