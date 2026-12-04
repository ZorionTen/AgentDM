// Small interactive helpers. All prompts go to stdout; secrets are never echoed.
import { createInterface } from "node:readline/promises";
import { stdin, stdout } from "node:process";

export function isInteractive(): boolean {
  return Boolean(stdin.isTTY && stdout.isTTY);
}

export async function askYesNo(
  question: string,
  defaultValue = false,
): Promise<boolean> {
  if (!isInteractive()) {
    return defaultValue;
  }
  const rl = createInterface({ input: stdin, output: stdout, terminal: true });
  try {
    const suffix = defaultValue ? " [Y/n] " : " [y/N] ";
    const answer = (await rl.question(question + suffix)).trim().toLowerCase();
    if (!answer) {
      return defaultValue;
    }
    return answer === "y" || answer === "yes";
  } finally {
    rl.close();
  }
}

/**
 * Reads one line without echoing it on a TTY. On a pipe it reads all of stdin,
 * which keeps `echo "$TOKEN" | agentdm login` working.
 */
export async function readSecret(prompt: string): Promise<string> {
  stdout.write(prompt);

  if (!stdin.isTTY) {
    const chunks: string[] = [];
    for await (const chunk of stdin) {
      chunks.push(String(chunk));
    }
    return chunks.join("").trim();
  }

  const rl = createInterface({ input: stdin, output: stdout, terminal: true });
  const internal = rl as unknown as {
    _writeToOutput?: (text: string) => void;
  };
  if (typeof internal._writeToOutput === "function") {
    internal._writeToOutput = () => {};
  }
  try {
    const answer = await rl.question("");
    stdout.write("\n");
    return answer.trim();
  } finally {
    rl.close();
  }
}
