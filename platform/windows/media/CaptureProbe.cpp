#include "DesktopCapture.h"
#include <cstdio>
#include <cstdlib>

int main(int argc, char** argv) {
    if (argc != 2 || lstrcmpA(argv[1], "--probe") != 0) {
        fputs("Run with --probe to inspect a local desktop stream. It never writes images, sends data, or installs drivers.\n", stderr);
        return 2;
    }
    for (UINT a = 0; a < 8; ++a) {
      for (UINT o = 0; o < 8; ++o) {
        locallink::DesktopCapture c;
        HRESULT hr = c.open(a,o);
        if (hr == DXGI_ERROR_NOT_FOUND) break;
        if (FAILED(hr)) { printf("adapter=%u output=%u open_error=%#lx\n", a,o,(unsigned long)hr); break; }
        auto mode = c.nominalMode();
        const auto monitor = c.monitor();
        printf("adapter=%u vendor=%#x output=%u capture=%ux%u dxgi_initial=%u refresh=%u/%u monitor_bpc=%u monitor_space=%u\n",
               a,c.adapter().VendorId,o,mode.Width,mode.Height,(unsigned)mode.Format,
               mode.RefreshRate.Numerator,mode.RefreshRate.Denominator,
               c.extendedMonitorInfo()?monitor.BitsPerColor:0,
               c.extendedMonitorInfo()? (unsigned)monitor.ColorSpace : 0);
        locallink::CapturedFrame f;
        hr = c.acquire(1000,f);
        if (SUCCEEDED(hr)) {
            printf("frame=%ux%u capture_dxgi_format=%u timestamp=%lld\n",f.description.Width,f.description.Height,
               (unsigned)f.description.Format,(long long)f.info.LastPresentTime.QuadPart);
            c.releaseFrame();
        } else printf("frame_wait_result=%#lx\n",(unsigned long)hr);
      }
    }
    return 0;
}
