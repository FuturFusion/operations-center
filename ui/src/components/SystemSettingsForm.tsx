import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { useFormik } from "formik";
import { SystemSettings } from "types/settings";
import { LogLevel } from "util/settings";

interface Props {
  settings?: SystemSettings;
  onSubmit: (values: SystemSettings) => Promise<void>;
}

const SystemSettingsForm: FC<Props> = ({ settings, onSubmit }) => {
  const formikInitialValues: SystemSettings = {
    log_level: settings?.log_level ?? "",
    log_levels: settings?.log_levels ?? {},
    server_registration_scriptlet:
      settings?.server_registration_scriptlet ?? "",
    pprof_enabled: settings?.pprof_enabled ?? false,
    metrics_enabled: settings?.metrics_enabled ?? true,
    metrics_components: settings?.metrics_components ?? [],
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    onSubmit: (values: SystemSettings) => {
      return onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="log_level">
            <Form.Label>Log level</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Default log level of the Operations Center logs. In an Operations
              Center cluster, the log level, pprof and metrics settings apply
              only to the member that serves this page. To set log levels per
              component or to choose the metrics components, run{" "}
              <code>operations-center system settings edit</code>.
            </Form.Text>
            <Form.Select
              name="log_level"
              value={formik.values.log_level}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={!!formik.errors.log_level && formik.touched.log_level}
              disabled={formik.isSubmitting}
            >
              <option key="" value="">
                Default (WARN)
              </option>
              {Object.values(LogLevel).map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </Form.Select>
            <Form.Control.Feedback type="invalid">
              {formik.errors.log_level}
            </Form.Control.Feedback>
          </Form.Group>
          <Form.Group
            className="mb-1 d-flex align-items-center gap-2"
            controlId="pprof_enabled"
          >
            <Form.Check
              type="checkbox"
              name="pprof_enabled"
              checked={formik.values.pprof_enabled}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              disabled={formik.isSubmitting}
            />
            <Form.Label className="me-2 mb-0">
              Enable pprof debug endpoints
            </Form.Label>
          </Form.Group>
          <Form.Text muted className="d-block mb-3">
            Serves the Go runtime profiling data below{" "}
            <code>/internal/debug/pprof/</code>, for example to investigate an
            issue with the development team.
          </Form.Text>
          <Form.Group
            className="mb-1 d-flex align-items-center gap-2"
            controlId="metrics_enabled"
          >
            <Form.Check
              type="checkbox"
              name="metrics_enabled"
              checked={formik.values.metrics_enabled}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              disabled={formik.isSubmitting}
            />
            <Form.Label className="me-2 mb-0">
              Enable metrics endpoint
            </Form.Label>
          </Form.Group>
          <Form.Text muted className="d-block mb-3">
            Serves the metrics at <code>/1.0/metrics</code>.
          </Form.Text>
          <Form.Group
            className="mb-3"
            controlId="server_registration_scriptlet"
          >
            <Form.Label>Server registration scriptlet</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Starlark scriptlet that runs when a server registers. The entry
              point is the function <code>server_registration</code>. It can set
              properties of the server and change its configuration.
            </Form.Text>
            <Form.Control
              type="text"
              as="textarea"
              rows={10}
              name="server_registration_scriptlet"
              value={formik.values.server_registration_scriptlet}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              disabled={formik.isSubmitting}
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

export default SystemSettingsForm;
