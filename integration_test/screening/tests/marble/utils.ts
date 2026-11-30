import { StartedNetwork, StartedTestContainer } from "testcontainers";

export const NATIVE_ARCH = `linux/${process.arch == "x64" ? "x86_64" : process.arch}`;
export const X86_64 = "linux/x86_64";

export const uri = (
	network: StartedNetwork,
	container: StartedTestContainer,
	port: number,
): string => {
	return `http://localhost:${container.getMappedPort(port)}`;
};

export const waitFor = async <T>(
	description: string,
	fn: () => Promise<T | undefined>,
	timeoutMs: number,
): Promise<T> => {
	const deadline = Date.now() + timeoutMs;

	while (Date.now() < deadline) {
		const result = await fn();

		if (result !== undefined) {
			return result;
		}

		await new Promise((resolve) => setTimeout(resolve, 1000));
	}

	throw new Error(`timed out after ${timeoutMs}ms waiting for ${description}`);
};
