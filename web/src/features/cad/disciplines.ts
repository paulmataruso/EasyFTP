// SPDX-License-Identifier: AGPL-3.0-only

/** 'Other' holds IFC types outside the table below, so every element belongs to exactly one layer. */
export const DISCIPLINES = ['Architecture', 'Structure', 'HVAC', 'Plumbing', 'Electrical', 'Other'] as const
export type Discipline = (typeof DISCIPLINES)[number]

const TYPES: Record<Exclude<Discipline, 'Other'>, string[]> = {
  Architecture: ['IFCWALL', 'IFCWALLSTANDARDCASE', 'IFCSLAB', 'IFCDOOR', 'IFCWINDOW', 'IFCROOF'],
  Structure: ['IFCCOLUMN', 'IFCBEAM', 'IFCMEMBER', 'IFCRAILING', 'IFCSTAIR', 'IFCFOOTING'],
  HVAC: ['IFCDUCTSEGMENT', 'IFCDUCTFITTING', 'IFCAIRTERMINAL', 'IFCUNITARYEQUIPMENT', 'IFCFAN'],
  Plumbing: ['IFCPIPESEGMENT', 'IFCPIPEFITTING', 'IFCSANITARYTERMINAL', 'IFCVALVE', 'IFCPUMP', 'IFCTANK', 'IFCHEATEXCHANGER', 'IFCFLOWSTORAGEDEVICE'],
  Electrical: ['IFCCABLECARRIERSEGMENT', 'IFCCABLECARRIERFITTING', 'IFCLIGHTFIXTURE', 'IFCELECTRICDISTRIBUTIONBOARD', 'IFCELECTRICAPPLIANCE', 'IFCCABLESEGMENT', 'IFCCABLEFITTING', 'IFCELECTRICGENERATOR', 'IFCTRANSFORMER', 'IFCSWITCHINGDEVICE', 'IFCPROTECTIVEDEVICE', 'IFCMOTORCONNECTION'],
}

const BY_TYPE = new Map(Object.entries(TYPES).flatMap(([d, types]) => types.map((t) => [t, d as Discipline] as const)))

export const disciplineOf = (ifcType: string): Discipline => BY_TYPE.get(ifcType.toUpperCase()) ?? 'Other'
