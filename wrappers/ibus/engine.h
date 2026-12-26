#ifndef IMECORE_IBUS_ENGINE_H
#define IMECORE_IBUS_ENGINE_H

#include <ibus.h>

G_BEGIN_DECLS

#define IBUS_TYPE_IMECORE_ENGINE (ibus_imecore_engine_get_type())

GType ibus_imecore_engine_get_type(void);

/* Start asynchronous dictionary loading and preference file monitoring. */
gboolean ibus_imecore_engine_setup(void);
void ibus_imecore_engine_teardown(void);

G_END_DECLS

#endif
