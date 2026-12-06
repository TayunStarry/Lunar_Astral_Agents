#include "threading.h"
#include <mutex>

std::mutex sn_critical_section_mutex;

void sn_critical_section_start() {
    sn_critical_section_mutex.lock();
}

void sn_critical_section_end(void) {
    sn_critical_section_mutex.unlock();
}
