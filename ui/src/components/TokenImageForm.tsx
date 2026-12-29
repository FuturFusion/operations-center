import { FC } from "react";
import { Form } from "react-bootstrap";
import { FormikProps } from "formik/dist/types";
import ArchSelect from "components/ArchSelect";
import BootSecuritySelect from "components/BootSecuritySelect";
import ImageTypeSelect from "components/ImageTypeSelect";
import PrimaryApplicationSelect from "components/PrimaryApplicationSelect";
import SecondaryIncusSelect from "components/SecondaryIncusSelect";
import { TokenImageFormValues } from "types/token";
import { IncusServerTypeString } from "util/server";
import { DriveSortOrder } from "util/token";

interface Props {
  formik: FormikProps<TokenImageFormValues>;
}

const TokenImageForm: FC<Props> = ({ formik }) => {
  return (
    <div>
      <Form noValidate>
        <ImageTypeSelect
          value={formik.values.type}
          onChange={(val) => formik.setFieldValue("type", val)}
        />
        <ArchSelect
          value={formik.values.architecture}
          onChange={(val) => formik.setFieldValue("architecture", val)}
        />
        <Form.Group className="mb-4">
          <Form.Label>Installation target</Form.Label>
          <Form.Check
            type="checkbox"
            id="force-install"
            label="Install even if the target drive contains data"
            name="seeds.install.force_install"
            checked={formik.values.seeds.install.force_install}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
          />
          <Form.Check
            type="checkbox"
            id="force-reboot"
            label="Automatically reboot after installation"
            name="seeds.install.force_reboot"
            checked={formik.values.seeds.install.force_reboot}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
            className="mb-3"
          />
          <Form.Text muted className="d-block">
            If the target drive contains data, Hypervisor OS installs only if
            you select &quot;Install even if the target drive contains
            data&quot;. It then overwrites the data. Without automatic reboot,
            the server waits until you remove the installation media.
          </Form.Text>
          <h6 className="mt-4">Drive selection</h6>
          <Form.Text muted className="d-block mb-2">
            All criteria that are set must match. If no criterion is set,
            Hypervisor OS installs only if the server has exactly one drive.
          </Form.Text>
          <Form.Label>Drive ID</Form.Label>
          <Form.Text muted className="d-block mb-1">
            Part of the drive ID in <code>/dev/disk/by-id/</code>. The match is
            case sensitive.
          </Form.Text>
          <Form.Control
            type="text"
            name="seeds.install.target.id"
            placeholder="nvme-eui.123456789"
            value={formik.values.seeds.install.target.id}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
            className="mb-3"
          />
          <Form.Label>Bus</Form.Label>
          <Form.Text muted className="d-block mb-1">
            Bus type of the drive, for example <code>nvme</code>,{" "}
            <code>scsi</code> or <code>usb</code>. The case does not matter.
          </Form.Text>
          <Form.Control
            type="text"
            name="seeds.install.target.bus"
            placeholder="nvme"
            value={formik.values.seeds.install.target.bus}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
            className="mb-3"
          />
          <Form.Label>Minimum size</Form.Label>
          <Form.Text muted className="d-block mb-1">
            For example 50GiB.
          </Form.Text>
          <Form.Control
            type="text"
            name="seeds.install.target.min_size"
            placeholder="50GiB"
            value={formik.values.seeds.install.target.min_size}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
            className="mb-3"
          />
          <Form.Label>Maximum size</Form.Label>
          <Form.Text muted className="d-block mb-1">
            For example 1TiB.
          </Form.Text>
          <Form.Control
            type="text"
            name="seeds.install.target.max_size"
            placeholder="200GiB"
            value={formik.values.seeds.install.target.max_size}
            onChange={formik.handleChange}
            onBlur={formik.handleBlur}
            className="mb-3"
          />
          <Form.Label>If more than one drive matches</Form.Label>
          <Form.Check
            type="radio"
            id="drive-sort-order-single"
            label="Fail the installation"
            name="seeds.install.target.sort_order"
            checked={
              formik.values.seeds.install.target.sort_order ==
              DriveSortOrder.SINGLE
            }
            onChange={() =>
              formik.setFieldValue(
                "seeds.install.target.sort_order",
                DriveSortOrder.SINGLE,
              )
            }
          />
          <Form.Check
            type="radio"
            id="drive-sort-order-smallest"
            label="Use the smallest drive"
            name="seeds.install.target.sort_order"
            checked={
              formik.values.seeds.install.target.sort_order ==
              DriveSortOrder.SMALLEST
            }
            onChange={() =>
              formik.setFieldValue(
                "seeds.install.target.sort_order",
                DriveSortOrder.SMALLEST,
              )
            }
          />
          <Form.Check
            type="radio"
            id="drive-sort-order-largest"
            label="Use the largest drive"
            name="seeds.install.target.sort_order"
            checked={
              formik.values.seeds.install.target.sort_order ==
              DriveSortOrder.LARGEST
            }
            onChange={() =>
              formik.setFieldValue(
                "seeds.install.target.sort_order",
                DriveSortOrder.LARGEST,
              )
            }
          />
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
            not nest it in a <code>config</code> block. The <code>config</code>{" "}
            block is only for the network configuration of an installed server.
            See the{" "}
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
        <BootSecuritySelect
          value={formik.values.seeds.install.boot_security}
          onChange={(val) =>
            formik.setFieldValue("seeds.install.boot_security", val)
          }
        />
      </Form>
    </div>
  );
};

export default TokenImageForm;
