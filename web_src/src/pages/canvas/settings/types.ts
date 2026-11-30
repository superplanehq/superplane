export type SettingsValues = {
  name: string;
  description: string;
};

export type SettingsSavePayload = {
  name: string;
  description: string;
};

export interface SettingsViewProps {
  initialValues: SettingsValues;
  canUpdateCanvas: boolean;
  canRenameCanvas?: boolean;
  nameReadOnlyReason?: string;
  isSaving: boolean;
  onSave: (values: SettingsSavePayload) => Promise<void>;
  onBackToCanvas?: () => void;
}
