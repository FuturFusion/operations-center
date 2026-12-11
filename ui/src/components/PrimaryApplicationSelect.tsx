import { FC } from "react";
import { Form } from "react-bootstrap";
import { useQuery } from "@tanstack/react-query";
import { fetchSettings } from "api/server";
import {
  primaryApplicationLabel,
  primaryApplicationOptions,
} from "util/server";

interface Props {
  value: string;
  onChange: (value: string) => void;
  isInvalid?: boolean;
}

const PrimaryApplicationSelect: FC<Props> = ({
  value,
  onChange,
  isInvalid,
}) => {
  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: fetchSettings,
  });

  const deployable = settings?.environment?.deployable_applications ?? [];
  const options = primaryApplicationOptions(deployable, value);

  return (
    <Form.Select
      value={value}
      onChange={(e) => onChange(e.target.value)}
      isInvalid={isInvalid}
    >
      {options.map((option) => (
        <option key={option} value={option}>
          {primaryApplicationLabel(deployable, option)}
        </option>
      ))}
    </Form.Select>
  );
};

export default PrimaryApplicationSelect;
