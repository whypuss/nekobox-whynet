package moe.matsuri.nb4a.proxy.whynet

import io.nekohasekai.sagernet.ktx.blankAsNull
import io.nekohasekai.sagernet.ktx.linkBuilder
import io.nekohasekai.sagernet.ktx.toLink
import io.nekohasekai.sagernet.ktx.urlSafe
import moe.matsuri.nb4a.SingBoxOptions
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

private val VALID_MODES = setOf("hybrid", "bond", "race", "udp", "tls")

fun buildSingBoxOutboundWhyNetBean(bean: WhyNetBean): SingBoxOptions.Outbound_WhyNetOptions {
    return SingBoxOptions.Outbound_WhyNetOptions().apply {
        type = if (bean.isYNet2 == true) "ynet2" else "whynet"
        server = bean.serverAddress
        server_port = bean.serverPort
        if ((bean.udpPort ?: 0) in 1..65535 && bean.udpPort != bean.serverPort) {
            udp_port = bean.udpPort
        }
        token = bean.token
        mode = bean.mode.blankAsNull()?.lowercase()?.takeIf { it in VALID_MODES } ?: "hybrid"
        sni = bean.sni.blankAsNull()
        insecure = bean.allowInsecure == true
        pin_sha256 = bean.pinSHA256.blankAsNull()
        if ((bean.upMbps ?: 0) > 0) {
            up_mbps = bean.upMbps
        }
        if ((bean.downMbps ?: 0) > 0) {
            down_mbps = bean.downMbps
        }
    }
}

fun WhyNetBean.toUri(): String {
    val builder = linkBuilder()
        .host(serverAddress)
        .port(serverPort)
        .username(token)
    if (!name.isNullOrBlank()) {
        builder.encodedFragment(name.urlSafe())
    }
    val m = mode.blankAsNull()?.lowercase()?.takeIf { it in VALID_MODES } ?: "hybrid"
    builder.addQueryParameter("mode", m)
    if ((udpPort ?: 0) in 1..65535 && udpPort != serverPort) {
        builder.addQueryParameter("udpPort", udpPort.toString())
    }
    if (!sni.isNullOrBlank()) {
        builder.addQueryParameter("sni", sni)
    }
    if (allowInsecure == true) {
        builder.addQueryParameter("insecure", "1")
    }
    if (!pinSHA256.isNullOrBlank()) {
        builder.addQueryParameter("pinSHA256", pinSHA256)
    }
    if ((upMbps ?: 0) > 0) {
        builder.addQueryParameter("up", upMbps.toString())
    }
    if ((downMbps ?: 0) > 0) {
        builder.addQueryParameter("down", downMbps.toString())
    }
    return builder.toLink(if (isYNet2 == true) "ynet2" else "whynet")
}

fun parseWhyNet(url: String): WhyNetBean {
    val trimmed = url.trim()
    val y2 = trimmed.startsWith("ynet2://", ignoreCase = true)
    val link = trimmed
        .replaceFirst("ynet2://", "https://", ignoreCase = true)
        .replaceFirst("whynet://", "https://", ignoreCase = true)
        .toHttpUrlOrNull() ?: error(
        "invalid whynet/ynet2 link $url"
    )
    return WhyNetBean().apply {
        isYNet2 = y2
        serverAddress = link.host
        serverPort = link.port
        name = link.fragment ?: ""
        token = link.username.ifBlank { link.queryParameter("token") ?: "" }
        mode = link.queryParameter("mode")?.lowercase()?.takeIf { it in VALID_MODES } ?: "hybrid"
        sni = link.queryParameter("sni") ?: ""
        pinSHA256 = link.queryParameter("pinSHA256")
            ?: link.queryParameter("pin_sha256")
            ?: ""
        val insecureParam = link.queryParameter("insecure") ?: link.queryParameter("allowInsecure")
        allowInsecure = if (insecureParam != null) {
            insecureParam == "1" || insecureParam.equals("true", ignoreCase = true)
        } else {
            false
        }
        upMbps = (link.queryParameter("upMbps") ?: link.queryParameter("up") ?: link.queryParameter("up_mbps"))?.toIntOrNull() ?: 0
        downMbps = (link.queryParameter("downMbps") ?: link.queryParameter("down") ?: link.queryParameter("down_mbps"))?.toIntOrNull() ?: 0
        udpPort = (link.queryParameter("udpPort") ?: link.queryParameter("udp_port"))?.toIntOrNull()?.takeIf { it in 1..65535 } ?: 0
    }
}
