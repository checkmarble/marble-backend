import fs from "fs";

import path from "path";
import {
	GenericContainer,
	getContainerRuntimeClient,
	ImageName,
	Wait,
} from "testcontainers";
import { NATIVE_ARCH } from "./utils";

const goVersion = (): string => {
	const goMod = fs.readFileSync(path.resolve("../../go.mod"), "utf-8");
	const match = goMod.match(/^go (\d+\.\d+(?:\.\d+)?)$/m);

	if (!match) {
		throw new Error("could not find go directive in go.mod");
	}

	return match[1];
};

export const buildMarble = async () => {
	if (fs.existsSync("../../marble-backend")) {
		return;
	}

	const BUILDER_IMAGE = `docker.io/library/golang:${goVersion()}`;
	const client = await getContainerRuntimeClient();

	await client.image.pull(ImageName.fromString(BUILDER_IMAGE), {
		force: true,
		platform: NATIVE_ARCH,
	});

	const builder = new GenericContainer(BUILDER_IMAGE)
		.withPlatform(NATIVE_ARCH)
		.withEnvironment({ CGO_ENABLED: "1" })
		.withWaitStrategy(Wait.forOneShotStartup())
		.withSecurityOpt("label=disable")
		.withStartupTimeout(10 * 60 * 1000)
		.withBindMounts([{ source: path.resolve("../.."), target: "/app" }])
		.withWorkingDir("/app")
		.withCommand(["sh", "-c", "go build -buildvcs=false -ldflags '-s -w' ."]);

	const startedBuilder = await builder.start();
	await startedBuilder.stop();
};
