import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { useFormik } from "formik";
import { SystemCluster } from "types/settings";

interface Props {
  cluster?: SystemCluster;
  onSubmit: (values: SystemCluster) => Promise<void>;
}

// The server refuses a threshold up to this value.
const minOfflineThresholdSeconds = 10;

const SystemClusterForm: FC<Props> = ({ cluster, onSubmit }) => {
  const formikInitialValues: SystemCluster = {
    offline_threshold_seconds: cluster?.offline_threshold_seconds ?? 0,
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    validate: (values: SystemCluster) => {
      if (values.offline_threshold_seconds <= minOfflineThresholdSeconds) {
        return {
          offline_threshold_seconds: `Must be greater than ${minOfflineThresholdSeconds} seconds`,
        };
      }

      return {};
    },
    onSubmit: (values: SystemCluster) => {
      return onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="offline_threshold_seconds">
            <Form.Label>Offline threshold (seconds)</Form.Label>
            <Form.Control
              type="number"
              name="offline_threshold_seconds"
              min={minOfflineThresholdSeconds + 1}
              value={formik.values.offline_threshold_seconds}
              onChange={(e) =>
                formik.setFieldValue(
                  "offline_threshold_seconds",
                  Number(e.target.value),
                )
              }
              onBlur={formik.handleBlur}
              isInvalid={
                !!formik.errors.offline_threshold_seconds &&
                formik.touched.offline_threshold_seconds
              }
              disabled={formik.isSubmitting}
            />
            <Form.Text muted>
              A member counts as offline if it sends no heartbeat for this time.
              The members send a heartbeat at half of this time.
            </Form.Text>
            <Form.Control.Feedback type="invalid">
              {formik.errors.offline_threshold_seconds}
            </Form.Control.Feedback>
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

export default SystemClusterForm;
