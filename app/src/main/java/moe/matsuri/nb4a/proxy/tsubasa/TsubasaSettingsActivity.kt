package moe.matsuri.nb4a.proxy.tsubasa

import android.os.Bundle
import androidx.preference.EditTextPreference
import androidx.preference.PreferenceFragmentCompat
import io.nekohasekai.sagernet.Key
import io.nekohasekai.sagernet.R
import io.nekohasekai.sagernet.database.preference.EditTextPreferenceModifiers
import io.nekohasekai.sagernet.ktx.applyDefaultValues
import io.nekohasekai.sagernet.ui.profile.ProfileSettingsActivity
import moe.matsuri.nb4a.proxy.PreferenceBinding
import moe.matsuri.nb4a.proxy.PreferenceBindingManager
import moe.matsuri.nb4a.proxy.Type

class TsubasaSettingsActivity : ProfileSettingsActivity<TsubasaBean>() {
    override fun createEntity() = TsubasaBean().applyDefaultValues()

    private val pbm = PreferenceBindingManager()
    private val name = pbm.add(PreferenceBinding(Type.Text, "name"))
    private val serverAddress = pbm.add(PreferenceBinding(Type.Text, "serverAddress"))
    private val serverPort = pbm.add(PreferenceBinding(Type.TextToInt, "serverPort"))
    private val password = pbm.add(PreferenceBinding(Type.Text, "password"))
    private val transport = pbm.add(PreferenceBinding(Type.Text, "transport"))
    private val obfs = pbm.add(PreferenceBinding(Type.Text, "obfs"))
    private val look = pbm.add(PreferenceBinding(Type.Text, "look"))
    private val sni = pbm.add(PreferenceBinding(Type.Text, "sni"))
    private val also = pbm.add(PreferenceBinding(Type.Text, "also"))
    private val via = pbm.add(PreferenceBinding(Type.Text, "via"))
    private val fec = pbm.add(PreferenceBinding(Type.Bool, "fec"))
    private val mtu = pbm.add(PreferenceBinding(Type.TextToInt, "mtu"))
    private val paths = pbm.add(PreferenceBinding(Type.TextToInt, "paths"))

    override fun TsubasaBean.init() {
        pbm.writeToCacheAll(this)
    }

    override fun TsubasaBean.serialize() {
        pbm.fromCacheAll(this)
    }

    override fun PreferenceFragmentCompat.createPreferences(
        savedInstanceState: Bundle?,
        rootKey: String?
    ) {
        addPreferencesFromResource(R.xml.tsubasa_preferences)

        findPreference<EditTextPreference>(Key.SERVER_PORT)!!.apply {
            setOnBindEditTextListener(EditTextPreferenceModifiers.Port)
        }
        findPreference<EditTextPreference>("mtu")!!.apply {
            setOnBindEditTextListener(EditTextPreferenceModifiers.Number)
        }
        findPreference<EditTextPreference>("paths")!!.apply {
            setOnBindEditTextListener(EditTextPreferenceModifiers.Number)
        }
        findPreference<EditTextPreference>("password")!!.apply {
            summaryProvider = PasswordSummaryProvider
        }
    }
}
