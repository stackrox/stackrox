import com.google.protobuf.gradle.id
import org.gradle.api.tasks.testing.logging.TestExceptionFormat
import org.gradle.api.tasks.testing.TestListener
import java.time.Duration

plugins {
    alias(libs.plugins.protobuf)
    groovy
    codenarc
}

codenarc {
    configFile = file("./codenarc-rules.groovy")
    reportFormat = "text"
}

protobuf {
    // There is no protoc-grpc-gen for Apple Silicon (M1), so if you are running on it, force the osx-x86_64 version
    // See https://github.com/grpc/grpc-java/issues/7690
    var protocGenArch = ""
    if (System.getProperty("os.arch") == "aarch64" && System.getProperty("os.name").lowercase().contains("mac")) {
        protocGenArch = ":osx-x86_64"
    }
    protoc { artifact = "com.google.protobuf:protoc:${libs.versions.protobuf.get()}" }
    plugins {
        id("grpc") {
            artifact = "io.grpc:protoc-gen-grpc-java:${libs.versions.grpc.get()}${protocGenArch}"
        }
    }
    generateProtoTasks {
        all().forEach { task ->
            task.plugins {
                id("grpc")
            }
        }
    }
}

// Assign all Java source dirs to Groovy, as the groovy compiler should take care of them.
// Keep proto-generated sources in java.srcDirs to avoid Groovy compiler OOM on large files.
afterEvaluate {
    val protoGeneratedPath = "generated${File.separator}sources${File.separator}proto"

    project.sourceSets.forEach { sourceSet ->
        // Partition sources: proto-generated vs user Java
        val (protoGenerated, userJava) = sourceSet.java.srcDirs.partition {
            it.path.contains(protoGeneratedPath)
        }

        sourceSet.groovy.setSrcDirs(sourceSet.groovy.srcDirs + userJava)
        sourceSet.java.setSrcDirs(protoGenerated)
    }

    // Ensure proto files are generated and compiled before Groovy compilation
    listOf("", "Test").forEach { prefix ->
        tasks.named("compile${prefix}Java") {
            dependsOn("generate${prefix}Proto")
        }
        tasks.named("compile${prefix}Groovy") {
            dependsOn("compile${prefix}Java")
        }
    }
}

dependencies {
    // grpc and protobuf
    implementation(libs.gson)
    implementation(libs.proto.google.common.protos)
    implementation(libs.grpc.alts)
    implementation(libs.grpc.netty)
    implementation(libs.grpc.protobuf)
    implementation(libs.grpc.stub)
    implementation(libs.grpc.auth)
    implementation(libs.netty.tcnative.boringssl.static)

    implementation(platform(libs.groovy.bom))
    implementation(libs.groovy)
    implementation(libs.groovy.json)
    implementation(platform(libs.spock.bom))
    implementation(libs.spock.core)
    implementation(libs.spock.junit4)
    // Gradle 9 requires the JUnit Platform launcher explicitly.
    runtimeOnly("org.junit.platform:junit-platform-launcher")
    implementation(libs.rest.assured)
    implementation(libs.rest.assured.json.path)
    implementation(libs.rest.assured.xml.path)
    testImplementation(libs.snakeyaml)
    implementation(libs.logback.classic)
    testImplementation(libs.jackson.core)
    testImplementation(libs.jackson.annotations)
    testImplementation(libs.jackson.databind)
    implementation(libs.protobuf.java)
    implementation(libs.protobuf.java.util)

    // Use the Kubernetes API
    implementation(libs.kubernetes.client)
    implementation(libs.openshift.client)

    implementation(libs.client.java)

    implementation(libs.commons.httpclient)
    implementation(libs.httpclient)

    implementation(libs.opencsv)

    implementation(libs.commons.cli)

    implementation(libs.commons.exec)

    //JavaMail for mail verifications
    implementation(libs.javax.mail)

    //Slack API
    implementation(libs.slack.api.client)

    // JAX-B dependencies for JDK 9+
    implementation(libs.jaxb.api)
    implementation(libs.jaxb.runtime)

    // Required to make codenarc work with JDK 14.
    // See https://github.com/gradle/gradle/issues/12646.
    constraints {
        codenarc("org.codehaus.groovy:groovy:2.5.10")
        codenarc("org.codehaus.groovy:groovy-xml:2.5.23")
    }

    implementation(libs.javers.core)
    implementation(libs.picocontainer)

    implementation(libs.commons.codec)
    implementation(libs.uuid.creator)

    implementation(projects.annotations)
}

tasks.withType<GroovyCompile>().configureEach {
    groovyOptions.forkOptions.memoryMaximumSize = "4g"
}

// Apply some base attributes to all the test tasks.
tasks.withType<Test>().configureEach {
    testLogging {
        showStandardStreams = true
        exceptionFormat = TestExceptionFormat.FULL
        events("passed", "skipped", "failed")
    }
    timeout = Duration.ofMinutes(630)

    // This ensures that repeated invocations of tests actually run the tests.
    // Otherwise, if the tests pass, Gradle "caches" the result and doesn"t actually run the tests,
    // which is not the behaviour we expect of E2Es.
    // https://stackoverflow.com/questions/42175235/force-gradle-to-run-task-even-if-it-is-up-to-date/42185919
    outputs.upToDateWhen { false }

    reports {
        junitXml.isOutputPerTestCase = true
        junitXml.mergeReruns = true
    }

    useJUnitPlatform();

    // Gradle 9: registered Test tasks (testBAT, testSMOKE, etc.) don't
    // inherit testClassesDirs from the test source set. Wire explicitly
    // so test discovery finds compiled classes.
    val testSourceSet = project.sourceSets["test"]
    testClassesDirs = testSourceSet.output.classesDirs
    classpath = testSourceSet.runtimeClasspath

    // Catches the case when tag filters match nothing: the task runs but
    // zero tests execute. This is different case than NO-SOURCE handled below with afterTask hook.
    addTestListener(object : TestListener {
        override fun afterSuite(suite: TestDescriptor, result: TestResult) {
            if (suite.parent == null && result.testCount == 0L) {
                throw GradleException(
                    "No tests were executed in task '${name}'. " +
                    "This likely means no tests matched the configured filters. " +
                    "Check your tests selection (e.g. includeTags/excludeTags)."
                )
            }
        }
    })
}

tasks.register<Test>("testParallel") {
    systemProperty("spock.configuration", rootProject.file("src/test/resources/ParallelSpockConfig.groovy"))
    useJUnitPlatform {
        includeTags("Parallel")
    }
}

tasks.register<Test>("testRest") {
    useJUnitPlatform {
        excludeTags("Parallel", "Upgrade", "SensorBounce")
    }
}

tasks.register<Test>("testParallelBAT") {
    systemProperty("spock.configuration", rootProject.file("src/test/resources/ParallelSpockConfig.groovy"))
    useJUnitPlatform {
        includeTags("Parallel & BAT")
    }
}

tasks.register<Test>("testBAT") {
    useJUnitPlatform {
        includeTags("BAT")
        excludeTags("Parallel")
    }
}

tasks.register<Test>("testSMOKE") {
    useJUnitPlatform {
        includeTags("SMOKE")
    }
}

tasks.register<Test>("testCOMPATIBILITY") {
    useJUnitPlatform {
        includeTags("COMPATIBILITY")
        excludeTags("SensorBounce")
    }
}

tasks.register<Test>("testCOMPATIBILITYSensorBounce") {
    useJUnitPlatform {
        includeTags("COMPATIBILITY & SensorBounce")
    }
}

tasks.register<Test>("testRUNTIME") {
    useJUnitPlatform {
        includeTags("RUNTIME")
    }
}

tasks.register<Test>("testPolicyEnforcement") {
    useJUnitPlatform {
        includeTags("PolicyEnforcement")
    }
}

tasks.register<Test>("testIntegration") {
    useJUnitPlatform {
        includeTags("Integration")
    }
}

tasks.register<Test>("testNetworkPolicySimulation") {
    useJUnitPlatform {
        includeTags("NetworkPolicySimulation")
    }
}

tasks.register<Test>("testUpgrade") {
    useJUnitPlatform {
        includeTags("Upgrade")
    }
}

tasks.register<Test>("testGraphQL") {
    useJUnitPlatform {
        includeTags("GraphQL")
    }
}

tasks.register<Test>("testSensorBounce") {
    useJUnitPlatform {
        includeTags("SensorBounce")
    }
}

tasks.register<JavaExec>("runSampleScript") {
    dependsOn("classes")
    if (project.hasProperty("runScript")) {
        mainClass = "sampleScripts." + project.properties["runScript"]
        classpath = sourceSets["main"].runtimeClasspath
    }
}

tasks.register<Test>("testPZ") {
    useJUnitPlatform {
        includeTags("PZ")
    }
}

tasks.register<Test>("testPZDebug") {
    useJUnitPlatform {
        includeTags("PZDebug")
    }
}

tasks.register<Test>("testDeploymentCheck") {
    useJUnitPlatform {
        includeTags("DeploymentCheck")
    }
}

// Fail the build if any Test task is skipped with NO-SOURCE. Gradle exits 0
// in this case, silently producing no test results. afterSuite/doFirst/doLast
// callbacks don't fire for NO-SOURCE tasks, so this project-level hook is
// the only reliable way to detect it.
// https://discuss.gradle.org/t/copy-task-how-to-fail-on-no-source/25581
// https://github.com/gradle/gradle/issues/36700
//
// afterTask is deprecated since Gradle 8.3 and incompatible with configuration
// cache (explicitly disabled in gradle.properties). No replacement exists for
// detecting NO-SOURCE skips — tracked in gradle/gradle#36700.
@Suppress("DEPRECATION")
gradle.taskGraph.afterTask {
    if (this is Test && this.state.noSource) {
        throw GradleException(
            "Test task '${this.path}' was skipped with NO-SOURCE. " +
            "Check that testClassesDirs and classpath are wired correctly."
        )
    }
}

allprojects {
    apply(plugin = "java")
    java {
        toolchain {
            languageVersion = JavaLanguageVersion.of(17)
        }
    }
}
