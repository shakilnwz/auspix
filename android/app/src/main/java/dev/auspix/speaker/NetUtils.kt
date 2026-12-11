package dev.auspix.speaker

import java.net.Inet4Address
import java.net.NetworkInterface

object NetUtils {
    fun localWifiIPv4(): String {
        return try {
            val candidates = mutableListOf<Pair<Int, String>>()
            val ifaces = NetworkInterface.getNetworkInterfaces() ?: return "No Wi-Fi"
            while (ifaces.hasMoreElements()) {
                val iface = ifaces.nextElement()
                if (!iface.isUp || iface.isLoopback || iface.isVirtual) continue
                val addrs = iface.inetAddresses
                while (addrs.hasMoreElements()) {
                    val addr = addrs.nextElement()
                    if (addr is Inet4Address && !addr.isLoopbackAddress && !addr.isLinkLocalAddress) {
                        val ip = addr.hostAddress ?: continue
                        val name = iface.name.lowercase()
                        val priority = when {
                            name.startsWith("wlan") -> 0
                            addr.isSiteLocalAddress -> 1
                            else -> 2
                        }
                        candidates.add(priority to ip)
                    }
                }
            }
            candidates.minByOrNull { it.first }?.second ?: "No Wi-Fi"
        } catch (_: Exception) {
            "No Wi-Fi"
        }
    }
}
