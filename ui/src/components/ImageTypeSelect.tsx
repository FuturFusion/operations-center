import { FC } from "react";
import { Form } from "react-bootstrap";

interface Props {
  value: string;
  onChange: (value: string) => void;
}

const ImageTypeSelect: FC<Props> = ({ value, onChange }) => {
  return (
    <Form.Group className="mb-4">
      <Form.Label>Image type</Form.Label>
      <Form.Check
        type="radio"
        id="image-type-iso"
        label="ISO (for virtual or physical CD-ROM and DVD drives)"
        name="type"
        value="iso"
        checked={value == "iso"}
        onChange={() => onChange("iso")}
      />
      <Form.Check
        type="radio"
        id="image-type-raw"
        label="Raw disk image (for virtual or physical USB sticks)"
        name="type"
        value="raw"
        checked={value == "raw"}
        onChange={() => onChange("raw")}
      />
    </Form.Group>
  );
};

export default ImageTypeSelect;
