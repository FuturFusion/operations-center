import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { FormikErrors, useFormik } from "formik";
import PrimaryApplicationSelect from "components/PrimaryApplicationSelect";
import SecondaryIncusSelect from "components/SecondaryIncusSelect";
import { useNotification } from "context/notificationContext";
import {
  TokenSeed,
  TokenSeedApplication,
  TokenSeedFormValues,
} from "types/token";
import { IncusServerTypeString, ServerTypeString } from "util/server";
import { secondaryIncusAppOptions } from "util/util";
import YAML from "yaml";

// Keep in sync with the token seed name validation of the API.
const tokenSeedNameRegexp = /^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/;

interface Props {
  seed?: TokenSeed;
  onSubmit: (tokenSeed: TokenSeed) => void;
  onRename?: (newName: string) => void;
}

const TokenSeedForm: FC<Props> = ({ seed, onSubmit, onRename }) => {
  const { notify } = useNotification();
  let formikInitialValues: TokenSeedFormValues = {
    name: "",
    description: "",
    public: false,
    seeds: {
      application: "",
      secondary_applications: [],
      migration_manager: "",
      operations_center: "",
      install: "",
      network: "",
    },
  };

  const getMainApplication = (apps: TokenSeedApplication[]): string => {
    return apps.find((app) => app.name in ServerTypeString)?.name ?? "";
  };

  const getSecondaryApplications = (apps: TokenSeedApplication[]): string[] => {
    return (
      apps
        .filter((app) => app.name in secondaryIncusAppOptions)
        .map((a) => a.name) ?? []
    );
  };

  if (seed) {
    formikInitialValues = {
      name: seed.name,
      description: seed.description,
      public: seed.public,
      seeds: {
        application: getMainApplication(
          seed.seeds.applications?.applications ?? [],
        ),
        secondary_applications: getSecondaryApplications(
          seed.seeds.applications?.applications ?? [],
        ),
        migration_manager: seed.seeds.migration_manager
          ? YAML.stringify(seed.seeds.migration_manager)
          : "",
        operations_center: seed.seeds.operations_center
          ? YAML.stringify(seed.seeds.operations_center)
          : "",
        install: seed.seeds.install ? YAML.stringify(seed.seeds.install) : "",
        network: seed.seeds.network ? YAML.stringify(seed.seeds.network) : "",
      },
    };
  }

  const validateForm = (
    values: TokenSeedFormValues,
  ): FormikErrors<TokenSeedFormValues> => {
    const errors: FormikErrors<TokenSeedFormValues> = {};

    // An unchanged name of an existing token seed is not validated.
    if (values.name !== seed?.name && !tokenSeedNameRegexp.test(values.name)) {
      errors.name =
        "Name must start with a letter or a digit, must only contain letters, digits, '.', '_' and '-' and must not be longer than 63 characters";
    }

    if (!values.seeds.application) {
      errors.seeds ??= {};
      errors.seeds.application = "Applications is required";
    }

    return errors;
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    validate: validateForm,
    onSubmit: (values: TokenSeedFormValues) => {
      let parsedInstall: TokenSeed["seeds"]["install"];
      let parsedNetwork: TokenSeed["seeds"]["network"];
      let parsedMigrationManager: TokenSeed["seeds"]["migration_manager"];
      let parsedOperationsCenter: TokenSeed["seeds"]["operations_center"];
      try {
        parsedInstall = YAML.parse(values.seeds.install);
        parsedNetwork = YAML.parse(values.seeds.network);
        parsedMigrationManager = YAML.parse(values.seeds.migration_manager);
        parsedOperationsCenter = YAML.parse(values.seeds.operations_center);
      } catch (error) {
        notify.error(`Error during yaml parsing: ${error}`);
        return;
      }

      let applications = [{ name: values.seeds.application }];
      if (
        Object.keys(IncusServerTypeString).includes(values.seeds.application)
      ) {
        applications = [
          ...applications,
          ...values.seeds.secondary_applications.map((app) => {
            return { name: app };
          }),
        ];
      }

      const tokenSeed: TokenSeed = {
        name: values.name,
        description: values.description,
        public: values.public,
        seeds: {
          applications: {
            version: "1",
            applications: applications,
          },
          install: parsedInstall,
          network: parsedNetwork,
          migration_manager: parsedMigrationManager,
          operations_center: parsedOperationsCenter,
        },
      };
      onSubmit(tokenSeed);
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <Form.Group className="mb-3" controlId="name">
            <Form.Label>Name</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Starts with a letter or a digit and contains only letters, digits,{" "}
              <code>.</code>, <code>_</code> and <code>-</code>. At most 63
              characters. The name is part of the download URL.
            </Form.Text>
            <div className="d-flex align-items-center gap-2">
              <Form.Control
                type="text"
                name="name"
                value={formik.values.name}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
                isInvalid={!!formik.errors.name && formik.touched.name}
              />
              {seed && (
                <Button
                  className="float-end"
                  variant="success"
                  disabled={!!formik.errors.name}
                  onClick={() => onRename?.(formik.values.name)}
                >
                  Rename
                </Button>
              )}
            </div>
            {!!formik.errors.name && formik.touched.name && (
              <Form.Control.Feedback type="invalid" className="d-block">
                {formik.errors.name}
              </Form.Control.Feedback>
            )}
          </Form.Group>
          <Form.Group className="mb-3" controlId="description">
            <Form.Label>Description</Form.Label>
            <Form.Control
              type="text"
              name="description"
              value={formik.values.description}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              isInvalid={
                !!formik.errors.description && formik.touched.description
              }
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.description}
            </Form.Control.Feedback>
          </Form.Group>
          <Form.Group className="mb-3" controlId="public">
            <Form.Label>Public</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Anyone with the URL can download the installation images of a
              public token seed without authentication. A deployment through the
              BMC needs a public token seed.
            </Form.Text>
            <Form.Select
              name="public"
              value={formik.values.public ? "true" : "false"}
              onChange={(e) =>
                formik.setFieldValue("public", e.target.value === "true")
              }
              onBlur={formik.handleBlur}
              isInvalid={!!formik.errors.public && formik.touched.public}
            >
              <option value="false">No</option>
              <option value="true">Yes</option>
            </Form.Select>
          </Form.Group>
          <Form.Group className="mb-4" controlId="application">
            <Form.Label>Application</Form.Label>
            <PrimaryApplicationSelect
              value={formik.values.seeds?.application}
              onChange={(val) => {
                formik.setFieldValue("seeds.application", val);
              }}
              isInvalid={!!formik.errors.seeds?.application}
            />
            <Form.Control.Feedback type="invalid">
              {formik.errors.seeds?.application}
            </Form.Control.Feedback>
          </Form.Group>
          {Object.keys(IncusServerTypeString).includes(
            formik.values.seeds.application,
          ) && (
            <SecondaryIncusSelect
              value={formik.values.seeds.secondary_applications}
              onChange={(val, checked) => {
                if (checked) {
                  formik.setFieldValue("seeds.secondary_applications", [
                    ...formik.values.seeds.secondary_applications,
                    val,
                  ]);
                } else {
                  formik.setFieldValue(
                    "seeds.secondary_applications",
                    formik.values.seeds.secondary_applications.filter(
                      (v) => v !== val,
                    ),
                  );
                }
              }}
            />
          )}
          {formik.values.seeds.application === "migration-manager" && (
            <Form.Group className="mb-4" controlId="migration-manager">
              <Form.Label>Migration Manager seed</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Seed of the Migration Manager application in YAML.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={6}
                name="seeds.migration_manager"
                value={formik.values.seeds.migration_manager}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
                className="editor"
              />
            </Form.Group>
          )}
          {formik.values.seeds.application === "operations-center" && (
            <Form.Group className="mb-4" controlId="operations-center">
              <Form.Label>Operations Center seed</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Seed of the Operations Center application in YAML.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={6}
                name="seeds.operations_center"
                value={formik.values.seeds.operations_center}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
                className="editor"
              />
            </Form.Group>
          )}
          <Form.Group className="mb-4" controlId="Install">
            <Form.Label>Install seed</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Install seed in YAML, for example the selection of the target
              drive.
            </Form.Text>
            <Form.Control
              type="text"
              as="textarea"
              rows={6}
              name="seeds.install"
              value={formik.values.seeds.install}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              className="editor"
            />
          </Form.Group>
          <Form.Group className="mb-4" controlId="network">
            <Form.Label>Network seed</Form.Label>
            <Form.Control
              type="text"
              as="textarea"
              rows={6}
              name="seeds.network"
              value={formik.values.seeds.network}
              onChange={formik.handleChange}
              onBlur={formik.handleBlur}
              className="editor"
            />
            <Form.Text muted>
              Network seed in YAML. Use the flat format of the network seed. Do
              not nest it in a <code>config</code> block. The{" "}
              <code>config</code> block is only for the network configuration of
              an installed server. See the{" "}
              <a
                href="https://docs.futurfusion.io/hypervisor-os/main/reference/seed/"
                target="_blank"
                rel="noopener noreferrer"
                className="data-table-link"
              >
                Hypervisor OS installation seed
              </a>
              .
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

export default TokenSeedForm;
