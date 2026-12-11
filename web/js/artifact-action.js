// Shared icon controls keep file and visualization actions accessible at narrow widths.
export function artifactAction(control, label, icon) {
  control.classList.add("artifact-action");
  control.setAttribute("aria-label", label);
  control.title = label;
  control.textContent = icon;
  return control;
}
