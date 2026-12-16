/**
 * The pass-through of a Select in the incident dialogs: the theme gives its dropdown icon no width (an unset variable),
 * so the icon overflows the field's border. Inline, as the theme's unlayered styles win over Tailwind utilities.
 */
export const SELECT_PT = { dropdown: { style: "width: 2.5rem" } }
