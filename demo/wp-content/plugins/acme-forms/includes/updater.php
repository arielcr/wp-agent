<?php
/**
 * Updates from the Acme Plugins store.
 *
 * Once a day, WP-Cron asks the store for the latest release, and the answer is
 * kept in the acme_forms_update_info option. Whenever WordPress saves its list
 * of plugin updates, that release is added to it if it is newer than this
 * version. Its requirements go with it, so WordPress can tell whether the site
 * can install it.
 *
 * @package Acme_Forms
 */

defined( 'ABSPATH' ) || exit;

add_action( 'acme_forms_check_update', 'acme_forms_check_update' );
add_filter( 'pre_set_site_transient_update_plugins', 'acme_forms_add_update' );

/**
 * Asks the store for the latest release and keeps the answer.
 */
function acme_forms_check_update() {
	$response = wp_remote_get(
		'https://updates.example.com/acme-forms/latest.json',
		array( 'timeout' => 10 )
	);
	if ( 200 !== wp_remote_retrieve_response_code( $response ) ) {
		return;
	}

	$release = json_decode( wp_remote_retrieve_body( $response ), true );
	if ( is_array( $release ) && ! empty( $release['version'] ) ) {
		update_option( 'acme_forms_update_info', $release, false );
	}
}

/**
 * Adds the latest release to WordPress's list of plugin updates.
 *
 * @param object|false $transient The update_plugins site transient.
 * @return object|false
 */
function acme_forms_add_update( $transient ) {
	$release = get_option( 'acme_forms_update_info' );
	if ( ! is_object( $transient ) || ! is_array( $release ) || empty( $release['version'] ) ) {
		return $transient;
	}
	if ( version_compare( $release['version'], ACME_FORMS_VERSION, '<=' ) ) {
		return $transient;
	}

	$transient->response[ ACME_FORMS_BASENAME ] = (object) array(
		'id'           => 'https://example.com/plugins/acme-forms/',
		'slug'         => 'acme-forms',
		'plugin'       => ACME_FORMS_BASENAME,
		'new_version'  => $release['version'],
		'url'          => 'https://example.com/plugins/acme-forms/',
		'package'      => isset( $release['package'] ) ? $release['package'] : '',
		'requires'     => isset( $release['requires'] ) ? $release['requires'] : '',
		'requires_php' => isset( $release['requires_php'] ) ? $release['requires_php'] : '',
		'tested'       => isset( $release['tested'] ) ? $release['tested'] : '',
	);

	return $transient;
}
