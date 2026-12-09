import { FC, KeyboardEvent, useMemo } from "react";
import { Form } from "react-bootstrap";
import { FormikErrors, useFormik } from "formik";
import ChannelSelect from "components/ChannelSelect";
import LoadingButton from "components/LoadingButton";
import KeyValueWidget from "components/KeyValueWidget";
import { useNotification } from "context/notificationContext";
import { useServers } from "context/useServers";
import { useClusterTemplates } from "context/useClusterTemplates";
import { ClusterPost } from "types/cluster";
import { validateConnectionURL } from "util/cluster";
import { IncusServerTypeString, ServerType } from "util/server";
import { handleCtrlA } from "util/util";
import YAML from "yaml";

enum CreateType {
  Manual = "manual",
  Template = "template",
}

interface Props {
  mode: string;
  onSubmit: (values: ClusterPost) => void;
}

const ClusterCreateForm: FC<Props> = ({ mode, onSubmit }) => {
  const { data: servers } = useServers("cluster==nil");
  const { data: templates } = useClusterTemplates();
  const { notify } = useNotification();

  const validateForm = (values: ClusterPost): FormikErrors<ClusterPost> => {
    const errors: FormikErrors<ClusterPost> = {};

    if (!values.name) {
      errors.name = "Name is required";
    }

    const connectionURLError = validateConnectionURL(values.connection_url);
    if (connectionURLError) {
      errors.connection_url = connectionURLError;
    }

    if (values.server_names.length <= 0) {
      errors.server_names = "List of server names can not be empty";
    }

    if (mode == CreateType.Template && values.cluster_template == "") {
      errors.cluster_template = "Template is required";
    }

    return errors;
  };

  const formikInitialValues: ClusterPost = {
    name: "",
    connection_url: "",
    channel: "",
    description: "",
    properties: {},
    server_names: [],
    server_type: Object.values(ServerType)[0],
    services_config: "",
    application_seed_config: "",
    cluster_template: "",
    cluster_template_variable_values: "",
    config: {
      rolling_restart: {
        post_restore_delay: "",
        restore_mode: "",
      },
    },
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    validate: validateForm,
    enableReinitialize: true,
    onSubmit: (values: ClusterPost, { setSubmitting }) => {
      let servicesConfig = {};
      let applicationSeedConfig = {};
      let variableValues = {};

      if (mode == CreateType.Manual) {
        try {
          servicesConfig = YAML.parse(values.services_config);
          applicationSeedConfig = YAML.parse(values.application_seed_config);
        } catch (error) {
          notify.error(`Error during YAML value parsing: ${error}`);
          setSubmitting(false);
          return;
        }
      } else {
        try {
          variableValues = YAML.parse(values.cluster_template_variable_values);
        } catch (error) {
          notify.error(`Error during variable values parsing: ${error}`);
          setSubmitting(false);
          return;
        }
      }

      return onSubmit({
        name: values.name,
        connection_url: values.connection_url,
        channel: values.channel,
        description: values.description,
        properties: values.properties,
        server_names: values.server_names,
        server_type: values.server_type,
        services_config: servicesConfig,
        application_seed_config: applicationSeedConfig,
        cluster_template: values.cluster_template,
        cluster_template_variable_values: variableValues,
        config: {
          rolling_restart: {
            post_restore_delay: "",
            restore_mode: "",
          },
        },
      });
    },
  });

  const filteredServers = useMemo(
    () => servers?.filter((s) => s.server_type === formik.values.server_type),
    [servers, formik.values.server_type],
  );

  const handleServersKeyDown = (e: KeyboardEvent<HTMLSelectElement>) => {
    e.preventDefault();
    formik.setFieldValue(
      "server_names",
      filteredServers?.map((s) => s.name) ?? [],
    );
  };

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-4" controlId="name">
            <Form.Label>Name</Form.Label>
            <Form.Control
              type="text"
              name="name"
              value={formik.values.name}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={!!formik.errors.name && formik.touched.name}
              disabled={formik.isSubmitting}
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.name}
            </Form.Control.Feedback>
          </Form.Group>
          <Form.Group className="mb-4" controlId="description">
            <Form.Label>Description</Form.Label>
            <Form.Control
              type="text"
              name="description"
              value={formik.values.description}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              disabled={formik.isSubmitting}
            />
          </Form.Group>
          <Form.Group className="mb-4" controlId="properties">
            <Form.Label>Properties</Form.Label>
            <KeyValueWidget
              value={formik.values.properties}
              onChange={(value) => formik.setFieldValue("properties", value)}
            />
          </Form.Group>
          <Form.Group className="mb-4" controlId="connectionURL">
            <Form.Label>Connection URL</Form.Label>
            <Form.Control
              type="text"
              name="connection_url"
              value={formik.values.connection_url}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={
                !!formik.errors.connection_url && formik.touched.connection_url
              }
              disabled={formik.isSubmitting}
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.connection_url}
            </Form.Control.Feedback>
          </Form.Group>
          <ChannelSelect
            formClasses="mb-4"
            value={formik.values.channel}
            onChange={(val) => formik.setFieldValue("channel", val)}
            disabled={formik.isSubmitting}
          />
          <Form.Group className="mb-4" controlId="serverType">
            <Form.Label>Server type</Form.Label>
            <Form.Select
              value={formik.values.server_type}
              onChange={(e) => {
                formik.setFieldValue("server_type", e.target.value);
                formik.setFieldValue("server_names", []);
              }}
              disabled={formik.isSubmitting}
            >
              {/* Cluster create offers every server type, also incus on HypervisorOS. */}
              {/* TODO: Revisit. Operations Center may only manage servers with the same OS as itself in the future. */}
              {Object.entries(IncusServerTypeString).map(([key, value]) => (
                <option key={key} value={key}>
                  {value}
                </option>
              ))}
            </Form.Select>
          </Form.Group>
          <Form.Group className="mb-4" controlId="serverNames">
            <Form.Label>Servers</Form.Label>
            <Form.Select
              multiple
              value={formik.values.server_names}
              onChange={(e) => {
                const selected = Array.from(
                  e.target.selectedOptions,
                  (option) => option.value,
                );
                formik.setFieldValue("server_names", selected);
              }}
              onKeyDown={handleCtrlA(handleServersKeyDown)}
              isInvalid={
                !!formik.errors.server_names && formik.touched.server_names
              }
              disabled={formik.isSubmitting}
            >
              {filteredServers?.map((server) => (
                <option key={server.name} value={server.name}>
                  {server.name}
                </option>
              ))}
            </Form.Select>
            <Form.Control.Feedback type="invalid">
              {formik.errors.server_names}
            </Form.Control.Feedback>
          </Form.Group>
          {mode == CreateType.Manual && (
            <>
              <Form.Group className="mb-4" controlId="servicesConfig">
                <Form.Label>Services config</Form.Label>
                <Form.Control
                  type="text"
                  as="textarea"
                  rows={6}
                  name="services_config"
                  value={formik.values.services_config}
                  onChange={formik.handleChange}
                  onBlur={formik.handleBlur}
                  disabled={formik.isSubmitting}
                  className="editor"
                />
              </Form.Group>
              <Form.Group className="mb-4" controlId="applicationSeedConfig">
                <Form.Label>Application seed config</Form.Label>
                <Form.Control
                  type="text"
                  as="textarea"
                  rows={6}
                  name="application_seed_config"
                  value={formik.values.application_seed_config}
                  onChange={formik.handleChange}
                  onBlur={formik.handleBlur}
                  disabled={formik.isSubmitting}
                  className="editor"
                />
              </Form.Group>
            </>
          )}
          {mode == CreateType.Template && (
            <>
              <Form.Group className="mb-4" controlId="templates">
                <Form.Label>Templates</Form.Label>
                <Form.Select
                  name="cluster_template"
                  value={formik.values.cluster_template}
                  onChange={formik.handleChange}
                  isInvalid={
                    !!formik.errors.cluster_template &&
                    formik.touched.cluster_template
                  }
                  disabled={formik.isSubmitting}
                >
                  <option key="" value=""></option>
                  {templates?.map((template) => (
                    <option key={template.name} value={template.name}>
                      {template.name}
                    </option>
                  ))}
                </Form.Select>
                <Form.Control.Feedback type="invalid">
                  {formik.errors.cluster_template}
                </Form.Control.Feedback>
              </Form.Group>
              <Form.Group className="mb-4" controlId="variables">
                <Form.Label>Variables</Form.Label>
                <Form.Control
                  type="text"
                  as="textarea"
                  rows={6}
                  name="cluster_template_variable_values"
                  value={formik.values.cluster_template_variable_values}
                  onChange={formik.handleChange}
                  onBlur={formik.handleBlur}
                  disabled={formik.isSubmitting}
                  className="editor"
                />
              </Form.Group>
            </>
          )}
        </Form>
      </div>
      <div className="fixed-footer p-3">
        <LoadingButton
          isLoading={formik.isSubmitting}
          className="float-end"
          variant="success"
          onClick={() => formik.handleSubmit()}
        >
          Create
        </LoadingButton>
      </div>
    </div>
  );
};

export default ClusterCreateForm;
