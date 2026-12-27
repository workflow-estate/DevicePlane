// SPDX-License-Identifier: MIT
// Guest-only module with no hardware bindings. Version 3 rejects insertion.
#include <linux/init.h>
#include <linux/module.h>

static int __init fixture_init(void)
{
    return DP_VERSION == 3 ? -EINVAL : 0;
}

static void __exit fixture_exit(void)
{
}

module_init(fixture_init);
module_exit(fixture_exit);
MODULE_LICENSE("Dual MIT/GPL");
MODULE_DESCRIPTION("DevicePlane disposable guest driver");
MODULE_VERSION(__stringify(DP_VERSION));
