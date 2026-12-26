// SPDX-License-Identifier: GPL-2.0-only
/*
 * The module of phone-module.bbclass's test (yocto/meta-phone-modtest):
 * built outside the kernel's tree, it loads under lockdown only signed
 * with the build directory's key.
 */
#include <linux/init.h>
#include <linux/module.h>

static int __init phone_modtest_init(void)
{
	pr_info("phone-modtest: loaded\n");
	return 0;
}

static void __exit phone_modtest_exit(void)
{
}

module_init(phone_modtest_init);
module_exit(phone_modtest_exit);
MODULE_DESCRIPTION("The out-of-tree module of phone-module.bbclass's test");
MODULE_LICENSE("GPL");
