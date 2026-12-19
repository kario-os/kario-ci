#ifndef KARIO_HAL_ECHO_H
#define KARIO_HAL_ECHO_H

/* The fake HAL service's interface, as AIDL would have it:

   package kario.hal.test;
   interface IEcho {
       String echo(String text);   // 1
       int pid();                  // 2: the serving process
   }
*/
#define ECHO_IFACE "kario.hal.test.IEcho"
#define ECHO_NAME ECHO_IFACE "/default"
#define ECHO_ECHO 1
#define ECHO_PID 2

/* The HAL host's binder device: a binderfs of its own (dev-binderfs.mount,
   phone-hal-servicemanager.service), under /dev, where phone-sandbox lets
   a helper open a device (camerad's HALDevice). */
#define HAL_DEVICE "/dev/binderfs/hal"

#endif
