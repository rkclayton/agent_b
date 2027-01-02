import {createAgentRobot} from "./agent-robot.js";

export function mailHeader(name, direction, title, mail) {
  const header = document.createElement("header");
  header.className = "chat-agent-mail job-mail-heading";
  const author = document.createElement("strong");
  author.textContent = name || "another agent";
  const route = document.createElement("span");
  route.textContent = direction + " " + (title ? "“" + title + "”" : "another agent");
  header.append(createAgentRobot(document), author, route);
  if (mail?.hop) {
    const details = document.createElement("details"), summary = document.createElement("summary");
    summary.textContent = "Details";
    details.append(summary, "Hop " + mail.hop + " of " + mail.limit);
    header.append(details);
  }
  return header;
}
