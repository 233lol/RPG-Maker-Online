export interface UserImportPreview {
  names: string[];
  admins: string[];
}

export const USER_IMPORT_EXAMPLE = "username,password,role,quota_mb\nalice,change-me-now,user,512\nbob,change-me-too,admin,0";

/** Best-effort preview of the CSV rows pasted in the batch import dialog. */
export function userImportPreview(text: string): UserImportPreview {
  const names: string[] = [];
  const admins: string[] = [];
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line || line.startsWith("#")) continue;
    const fields = line.split(",").map((s) => s.trim());
    if (i === 0 && fields[0] && fields[0].toLowerCase() === "username") continue;
    if (!fields[0]) continue;
    names.push(fields[0]);
    if ((fields[2] || "user").toLowerCase() === "admin") admins.push(fields[0]);
  }
  return { names, admins };
}
