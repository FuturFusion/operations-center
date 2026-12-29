import { FC } from "react";
import { Form } from "react-bootstrap";
import { secondaryIncusAppOptions } from "util/util";

interface Props {
  value: string[];
  onChange: (value: string, checked: boolean) => void;
}

const SecondaryIncusSelect: FC<Props> = ({ value, onChange }) => {
  return (
    <Form.Group className="mb-4">
      <Form.Label>Additional applications</Form.Label>
      {Object.entries(secondaryIncusAppOptions).map(([key, label]) => (
        <Form.Check
          key={key}
          type="checkbox"
          id={`application-${key}`}
          label={label}
          name={key}
          checked={value.includes(key)}
          onChange={(e) => onChange(key, e.target.checked)}
        />
      ))}
    </Form.Group>
  );
};

export default SecondaryIncusSelect;
