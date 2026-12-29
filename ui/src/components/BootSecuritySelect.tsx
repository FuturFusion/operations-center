import { FC } from "react";
import { Form } from "react-bootstrap";
import { BootSecurity } from "util/token";
import { BootSecurityType } from "types/token";

interface Props {
  value: BootSecurityType;
  onChange: (value: string) => void;
}

const BootSecuritySelect: FC<Props> = ({ value, onChange }) => {
  return (
    <Form.Group className="mb-4">
      <Form.Label>Boot security</Form.Label>
      <div className="form-text text-muted mb-3">
        Hypervisor OS uses UEFI Secure Boot and a TPM 2.0 (Trusted Platform
        Module) for a strong boot security. Some systems do not support these
        features fully. On such systems, install Hypervisor OS with a degraded
        boot security.
      </div>
      <Form.Check
        type="radio"
        id="boot-security-optimal"
        label="Optimal boot security (UEFI Secure Boot and TPM 2.0)"
        name="boot_security"
        checked={value == BootSecurity.OPTIMAL}
        onChange={() => onChange(BootSecurity.OPTIMAL)}
      />
      <Form.Check
        type="radio"
        id="boot-security-no-tpm"
        label="Degraded boot security (no TPM 2.0 module)"
        name="boot_security"
        checked={value == BootSecurity.NO_TPM}
        onChange={() => onChange(BootSecurity.NO_TPM)}
      />
      <Form.Check
        type="radio"
        id="boot-security-no-secure-boot"
        label="Degraded boot security (no Secure Boot)"
        name="boot_security"
        checked={value == BootSecurity.NO_SECURE_BOOT}
        onChange={() => onChange(BootSecurity.NO_SECURE_BOOT)}
      />
    </Form.Group>
  );
};

export default BootSecuritySelect;
