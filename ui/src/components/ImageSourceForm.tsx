import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { FormikErrors, useFormik } from "formik";
import { ImageSource } from "types/image_incus_source";
import { validateImageSourceName } from "util/image_source";

interface Props {
  source?: ImageSource;
  onSubmit: (values: ImageSource) => void;
}

const ImageSourceForm: FC<Props> = ({ source, onSubmit }) => {
  const formikInitialValues: ImageSource = {
    name: source?.name ?? "",
    url: source?.url ?? "",
    filter_expression: source?.filter_expression ?? "",
    last_updated: "",
  };

  const validateForm = (values: ImageSource): FormikErrors<ImageSource> => {
    const errors: FormikErrors<ImageSource> = {};

    // The name of an existing source cannot change.
    if (!source) {
      const nameError = validateImageSourceName(values.name);
      if (nameError) {
        errors.name = nameError;
      }
    }

    return errors;
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    validate: validateForm,
    onSubmit: (values: ImageSource) => {
      onSubmit(values);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="name">
            <Form.Label>Name</Form.Label>
            <Form.Control
              type="text"
              name="name"
              value={formik.values.name}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              disabled={!!source}
              isInvalid={!!formik.errors.name && formik.touched.name}
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.name}
            </Form.Control.Feedback>
          </Form.Group>
          <Form.Group className="mb-3" controlId="url">
            <Form.Label>URL</Form.Label>
            <Form.Text muted className="d-block mb-1">
              URL of a simplestreams server, for example{" "}
              <code>https://images.linuxcontainers.org</code>.
            </Form.Text>
            <Form.Control
              type="text"
              name="url"
              value={formik.values.url}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
          </Form.Group>
          <Form.Group className="mb-3" controlId="filter_expression">
            <Form.Label>Filter expression</Form.Label>
            <Form.Control
              type="text"
              name="filter_expression"
              value={formik.values.filter_expression}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
            />
            <Form.Text muted>
              Operations Center copies only the files that match, for example{" "}
              <code>
                operating_system == &quot;Debian&quot; &amp;&amp; architecture
                == &quot;amd64&quot;
              </code>
              . The fields are name, operating_system, release, architecture,
              variant, version, filename, file_type and size. Use{" "}
              <code>true</code> to copy all files.
            </Form.Text>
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

export default ImageSourceForm;
