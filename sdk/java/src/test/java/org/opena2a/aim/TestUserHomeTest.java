package org.opena2a.aim;

import org.junit.jupiter.api.Test;

import java.nio.file.Path;

import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * The test run has its own home directory under the build's target directory.
 *
 * The SDK keeps its keystore, credentials and caches in {@code .aim} under
 * {@code user.home}. The surefire settings in the pom point that property into
 * target, so no test writes to the home directory of whoever runs the suite.
 */
class TestUserHomeTest {

    @Test
    void userHomeIsInsideTheBuildDirectory() throws Exception {
        // Maven compiles this class to target/test-classes.
        Path testClasses = Path.of(TestUserHomeTest.class.getProtectionDomain()
                .getCodeSource().getLocation().toURI());
        Path target = testClasses.toAbsolutePath().normalize().getParent();
        Path home = Path.of(System.getProperty("user.home")).toAbsolutePath().normalize();

        assertTrue(home.startsWith(target) && !home.equals(target),
                "user.home is " + home + ", expected a folder inside " + target);
    }
}
